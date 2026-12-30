package monitor

import (
	"fmt"
	"slices"
	"strings"
	"time"
	_ "time/tzdata"

	"github.com/designa-team/designa-uptime/internal/checker"
	"github.com/designa-team/designa-uptime/internal/endpoints"
)

type Event struct {
	Slug     string    `json:"slug"`
	Name     string    `json:"name"`
	At       time.Time `json:"at"`
	Status   string    `json:"status"`
	HTTPCode int       `json:"httpCode"`
	Duration int64     `json:"durationSeconds,omitempty"`
}

// Only these fields may leave the private bucket.
type PublicSite struct {
	Slug         string            `json:"slug"`
	Name         string            `json:"name"`
	Group        string            `json:"group"`
	NodeAlias    string            `json:"nodeAlias"`
	Status       string            `json:"status"`
	ResponseTime int               `json:"responseTime"`
	HTTPCode     int               `json:"httpCode"`
	Uptime       float64           `json:"uptime"`
	CheckedAt    time.Time         `json:"checkedAt"`
	DownSince    *time.Time        `json:"downSince,omitempty"`
	Windows      map[string]Window `json:"windows"`
}
type Status struct {
	Status       string       `json:"status"`
	Mode         string       `json:"mode"`
	CatalogStale bool         `json:"catalogStale"`
	UpdatedAt    time.Time    `json:"updatedAt"`
	Sites        []PublicSite `json:"sites"`
	Events       []Event      `json:"events"`
}

type Batch struct {
	Text string
	Sent map[string]bool
}
type State struct {
	Mode           string
	Round          time.Time
	Updated        time.Time
	Stale          bool
	Catalog        []endpoints.Site
	History        map[string]*History
	Events         []Event
	Pending        []Batch
	PublishPending bool
	Changes        []Event
	Daily          map[string]Bucket
}

func (st *State) Public() Status {
	out := Status{Status: "operational", Mode: st.Mode, UpdatedAt: st.Updated, CatalogStale: st.Stale, Sites: []PublicSite{}, Events: append([]Event{}, st.Events...)}
	down := 0
	for _, s := range st.Catalog {
		if !s.Enabled {
			continue
		}
		h := st.History[s.Slug]
		p := PublicSite{Slug: s.Slug, Name: s.Name, Group: s.Group, NodeAlias: s.NodeAlias, Status: "up", HTTPCode: h.Last.Code, ResponseTime: h.Last.MS, CheckedAt: h.Last.At, DownSince: h.DownSince, Windows: h.windows(st.Round.Unix())}
		p.Uptime = p.Windows["all"].Uptime
		if !h.Last.Up() {
			down++
			p.Status = "down"
		}
		out.Sites = append(out.Sites, p)
	}
	switch {
	case len(out.Sites) == 0:
		out.Status = "no_data"
	case down == len(out.Sites):
		out.Status = "major_outage"
	case down > 0:
		out.Status = "partial_outage"
	}
	return out
}

var cdmx = func() *time.Location {
	loc, err := time.LoadLocation("America/Mexico_City")
	if err != nil {
		panic(err)
	}
	return loc
}()

func (st *State) queue(title string, messages []string) {
	text := title
	for _, line := range messages {
		if len(text)+len(line) > 3900 {
			st.Pending = append(st.Pending, Batch{Text: text, Sent: map[string]bool{}})
			text = title
		}
		text += "\n\n" + line
	}
	st.Pending = append(st.Pending, Batch{Text: text, Sent: map[string]bool{}})
}

func (st *State) record(round time.Time, mode string, sites []endpoints.Site, results map[string]checker.Result, stale bool) {
	firstLive := mode == "live" && st.Mode != "live"
	if mode != "live" {
		st.Pending = nil
	}
	if st.History == nil {
		st.History = make(map[string]*History)
	}
	st.Changes = nil
	st.Daily = nil
	if !st.Round.IsZero() && st.Round.Unix()/day != round.Unix()/day {
		st.Daily = map[string]Bucket{}
		for slug, h := range st.History {
			if len(h.Days) > 0 {
				last := h.Days[len(h.Days)-1]
				if last.Start == st.Round.Unix()/day*day {
					st.Daily[slug] = last
				}
			}
		}
	}
	var messages []string
	for _, s := range sites {
		h := st.History[s.Slug]
		if !s.Enabled {
			if h != nil {
				h.DownSince = nil
				h.Last = checker.Result{}
			}
			continue
		}
		if h == nil {
			h = &History{}
			st.History[s.Slug] = h
		}
		r := results[s.Slug]
		wasDown := h.DownSince != nil
		h.observe(round, r)
		ev := Event{Slug: s.Slug, Name: s.Name, At: r.At, HTTPCode: r.Code, Status: "down"}
		if wasDown && r.Up() {
			ev.Duration = max(0, int64(r.At.Sub(*h.DownSince).Seconds()))
			ev.Status = "up"
			h.DownSince = nil
		} else if !wasDown && !r.Up() {
			h.DownSince = &r.At
		}
		changed := wasDown != (h.DownSince != nil)
		if changed {
			st.Changes = append(st.Changes, ev)
		}
		if mode != "live" || (firstLive && r.Up()) || (!firstLive && !changed) {
			continue
		}
		label := "🔴 " + s.Name + " · " + r.Failure
		if r.Up() {
			label = fmt.Sprintf("🟢 %s · recuperado tras %s", s.Name, time.Duration(ev.Duration)*time.Second)
		}
		details := []string{s.Group}
		if s.NodeAlias != "" {
			details = append(details, s.NodeAlias)
		}
		if s.NodeName != "" {
			details = append(details, s.NodeName)
		}
		messages = append(messages, fmt.Sprintf("%s\n%s\n%s CDMX · %d intento(s)", label, strings.Join(details, " · "), r.At.In(cdmx).Format("02/01/2006 15:04"), r.Attempts))
	}
	if firstLive {
		st.queue(fmt.Sprintf("Monitor Designa · Inicio del monitoreo · %d de %d con fallas", len(messages), len(results)), messages)
	} else if len(messages) > 0 {
		st.queue("Monitor Designa · Cambios de estado", messages)
	}
	slices.SortFunc(st.Changes, func(a, b Event) int { return b.At.Compare(a.At) })
	st.Events = append(slices.Clone(st.Changes), st.Events...)
	if len(st.Events) > 100 {
		st.Events = st.Events[:100]
	}
	st.Catalog = sites
	st.Stale = stale
	st.Round = round
	st.Mode = mode
	st.Updated = time.Now().UTC()
	st.PublishPending = true
}
