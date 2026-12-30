// Package monitor coordinates one scheduled check. Only the private state is
// authoritative. After a crash, unfinished projections are rebuilt from it.
package monitor

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/designa-team/designa-uptime/internal/checker"
	"github.com/designa-team/designa-uptime/internal/endpoints"
)

type Catalog interface {
	List(context.Context) ([]endpoints.Site, error)
}
type Probes interface {
	Run(context.Context, []endpoints.Site, map[string]bool) (map[string]checker.Result, error)
}
type Notifications interface {
	Chats(context.Context) ([]string, error)
	Send(context.Context, string, string) error
}
type Storage interface {
	Load(context.Context) (State, string, error)
	Save(context.Context, *State, string) (string, error)
	Archive(context.Context, string, any) error
	Publish(context.Context, Status) error
}
type Engine struct {
	Catalog Catalog
	Checker Probes
	Store   Storage
	Alerts  Notifications
	Mode    string
}

type Snapshot struct {
	Round   time.Time                 `json:"round"`
	Updated time.Time                 `json:"updatedAt"`
	Stale   bool                      `json:"catalogStale"`
	Sites   map[string]checker.Result `json:"sites"`
}

func (st *State) publish(ctx context.Context, store Storage) error {
	key := st.Round.Format("2006-01-02/1504") + ".json"
	snapshot := Snapshot{Round: st.Round, Updated: st.Updated, Stale: st.Stale, Sites: map[string]checker.Result{}}
	for _, s := range st.Catalog {
		if s.Enabled {
			snapshot.Sites[s.Slug] = st.History[s.Slug].Last
		}
	}
	if err := store.Archive(ctx, "samples/"+key, snapshot); err != nil {
		return err
	}
	if len(st.Changes) > 0 {
		if err := store.Archive(ctx, "events/"+key, st.Changes); err != nil {
			return err
		}
	}
	if len(st.Daily) > 0 {
		var date string
		for _, v := range st.Daily {
			date = time.Unix(v.Start, 0).UTC().Format(time.DateOnly)
			break
		}
		if err := store.Archive(ctx, "days/"+date+".json", st.Daily); err != nil {
			return err
		}
	}
	if err := store.Publish(ctx, st.Public()); err != nil {
		return err
	}
	st.PublishPending = false
	st.Daily = nil
	st.Changes = nil
	return nil
}

func (e Engine) Run(ctx context.Context, at time.Time) error {
	if e.Mode != "pilot" && e.Mode != "live" {
		return errors.New("invalid mode")
	}
	if at.IsZero() {
		return errors.New("missing scheduledTime")
	}
	at = at.UTC().Truncate(5 * time.Minute)
	st, etag, err := e.Store.Load(ctx)
	if err != nil {
		return fmt.Errorf("load state: %w", err)
	}
	save := func() error {
		var err error
		etag, err = e.Store.Save(ctx, &st, etag)
		if err != nil {
			return fmt.Errorf("save state: %w", err)
		}
		return nil
	}
	// Finish a partially published round, even if the next event is a duplicate.
	if st.PublishPending {
		if err := st.publish(ctx, e.Store); err != nil {
			return fmt.Errorf("republish: %w", err)
		}
		if err := save(); err != nil {
			return err
		}
	}
	if at.After(st.Round) {
		readCtx, cancel := context.WithTimeout(ctx, 6*time.Second)
		sites, err := e.Catalog.List(readCtx)
		cancel()
		stale := err != nil || len(sites) == 0
		if stale {
			sites = st.Catalog
			if len(sites) == 0 {
				return errors.New("no valid catalog available")
			}
		}
		down := map[string]bool{}
		count := 0
		for _, s := range sites {
			if !s.Enabled {
				continue
			}
			count++
			if h := st.History[s.Slug]; h != nil {
				down[s.Slug] = h.DownSince != nil
			}
		}
		checkCtx, cancel := context.WithTimeout(ctx, 115*time.Second)
		results, err := e.Checker.Run(checkCtx, sites, down)
		cancel()
		if err != nil {
			return fmt.Errorf("check sites: %w", err)
		}
		if len(results) != count {
			return errors.New("incomplete checks")
		}
		st.record(at, e.Mode, sites, results, stale)
		if err = save(); err != nil {
			return err
		}
		if err = st.publish(ctx, e.Store); err != nil {
			return fmt.Errorf("publish: %w", err)
		}
		if err = save(); err != nil {
			return err
		}
	}
	if len(st.Pending) > 0 && e.Mode == "live" {
		if err := st.deliver(ctx, e.Alerts, save); err != nil {
			return err
		}
	}
	// Surface a degraded catalog through the Lambda errors alarm AFTER publication.
	if st.Stale {
		return errors.New("using last valid catalog")
	}
	return nil
}

func (st *State) deliver(ctx context.Context, alerts Notifications, save func() error) error {
	chats, err := alerts.Chats(ctx)
	if err != nil {
		return fmt.Errorf("telegram configuration: %w", err)
	}
	// Keep ordering for each chat without making an unavailable chat block
	// deliveries to other recipients. Checkpoint every acknowledged delivery.
	failed := make(map[string]bool)
	var failures []error
	for _, msg := range st.Pending {
		for _, chat := range chats {
			if msg.Sent[chat] || failed[chat] {
				continue
			}
			if err := alerts.Send(ctx, chat, msg.Text); err != nil {
				failed[chat] = true
				failures = append(failures, err)
				continue
			}
			msg.Sent[chat] = true
			if err := save(); err != nil {
				return err
			}
		}
	}
	st.Pending = slices.DeleteFunc(st.Pending, func(msg Batch) bool {
		for _, chat := range chats {
			if !msg.Sent[chat] {
				return false
			}
		}
		return true
	})
	if err := save(); err != nil {
		return err
	}
	return errors.Join(failures...)
}
