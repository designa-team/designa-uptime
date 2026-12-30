package monitor

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/designa-team/designa-uptime/internal/checker"
	"github.com/designa-team/designa-uptime/internal/endpoints"
)

type fake struct {
	sites                                                            []endpoints.Site
	raw                                                              []byte
	status                                                           Status
	archives                                                         map[string]bool
	now                                                              time.Time
	code, calls, publishes, version                                  int
	wasDown, failPublish, failCatalog, failSend, failSave, interrupt bool
	notified                                                         map[string]int
}

func (f *fake) List(context.Context) ([]endpoints.Site, error) {
	if f.failCatalog {
		return nil, errors.New("offline")
	}
	return f.sites, nil
}
func (f *fake) Run(ctx context.Context, sites []endpoints.Site, down map[string]bool) (map[string]checker.Result, error) {
	f.calls++
	if f.interrupt {
		return nil, context.DeadlineExceeded
	}
	r := map[string]checker.Result{}
	for _, s := range sites {
		if s.Enabled {
			f.wasDown = down[s.Slug]
			v := checker.Result{Code: f.code, MS: 320, Attempts: 1, At: f.now}
			if !v.Up() {
				v.Failure = "network"
			}
			r[s.Slug] = v
		}
	}
	return r, nil
}
func (f *fake) Load(context.Context) (State, string, error) {
	var s State
	if f.raw != nil {
		if err := json.Unmarshal(f.raw, &s); err != nil {
			return State{}, "", err
		}
	}
	return s, fmt.Sprint(f.version), nil
}
func (f *fake) Save(ctx context.Context, s *State, etag string) (string, error) {
	if f.failSave || etag != fmt.Sprint(f.version) {
		return "", errors.New("conflict")
	}
	f.version++
	b, err := json.Marshal(s)
	f.raw = b
	return fmt.Sprint(f.version), err
}
func (f *fake) Archive(_ context.Context, k string, _ any) error { f.archives[k] = true; return nil }
func (f *fake) Publish(_ context.Context, s Status) error {
	if f.failPublish {
		return errors.New("S3 unavailable")
	}
	f.status = s
	f.publishes++
	return nil
}
func (f *fake) Chats(context.Context) ([]string, error) { return []string{"one", "two"}, nil }
func (f *fake) Send(_ context.Context, id, text string) error {
	if f.failSend && id == "two" {
		return errors.New("chat failure")
	}
	if text == "" {
		return errors.New("empty notification")
	}
	f.notified[id]++
	return nil
}

func fixture() (*fake, *Engine) {
	f := &fake{now: time.Date(2026, 12, 30, 23, 55, 0, 0, time.UTC), code: 200, archives: map[string]bool{}, notified: map[string]int{}, sites: []endpoints.Site{
		{Slug: "demo", Name: "Demo", Group: "Designa", URL: "https://internal.example/query", NodeName: "secret-server", NodeAlias: "nodo-01", Enabled: true},
	}}
	return f, &Engine{Catalog: f, Checker: f, Alerts: f, Store: f, Mode: "pilot"}
}
func runOK(t *testing.T, f *fake, e *Engine) {
	t.Helper()
	if err := e.Run(t.Context(), f.now); err != nil {
		t.Fatal(err)
	}
}

func TestPilotLiveAndChanges(t *testing.T) {
	f, e := fixture()
	f.code = 502
	runOK(t, f, e)
	if f.status.Status != "major_outage" || len(f.status.Events) != 1 || f.status.Sites[0].DownSince == nil || len(f.notified) > 0 {
		t.Fatal(f.status)
	}
	data, _ := json.Marshal(f.status)
	for _, secret := range []string{"secret-server", "nodeName", "internal.example", "query", "Sent", "Pending"} {
		if strings.Contains(string(data), secret) {
			t.Fatal("private data exposed")
		}
	}
	if !strings.Contains(string(data), "nodo-01") {
		t.Fatal("missing alias")
	}
	f.now = f.now.Add(5 * time.Minute)
	e.Mode = "live"
	runOK(t, f, e)
	if !f.wasDown || len(f.status.Events) != 1 || f.notified["one"] != 1 || !f.archives["days/2026-12-30.json"] {
		t.Fatal(f.status)
	}
	runOK(t, f, e)
	if f.calls != 2 || f.publishes != 2 {
		t.Fatal("duplicated slot")
	}
	f.now = f.now.Add(5 * time.Minute)
	runOK(t, f, e)
	if f.notified["one"] != 1 {
		t.Fatal("alert repeated")
	}
	f.now = f.now.Add(5 * time.Minute)
	f.code = 200
	runOK(t, f, e)
	s := f.status.Sites[0]
	if s.Uptime != 25 || s.DownSince != nil || f.status.Events[0].Duration != 900 || f.status.Events[0].Status != "up" || f.notified["one"] != 2 {
		t.Fatal(f.status)
	}
	f.now = f.now.Add(5 * time.Minute)
	f.code = 0
	runOK(t, f, e)
	if f.wasDown || f.notified["two"] != 3 || f.status.Sites[0].Windows["day"].ResponseTime != 320 {
		t.Fatal(f.status)
	}
	f.sites[0].Enabled = false
	f.now = f.now.Add(5 * time.Minute)
	runOK(t, f, e)
	if f.status.Status != "no_data" || len(f.status.Sites) > 0 || f.notified["one"] != 3 {
		t.Fatal(f.status)
	}
}

func TestResumePublicationAndPartialDelivery(t *testing.T) {
	f, e := fixture()
	e.Mode = "live"
	f.failPublish = true
	if e.Run(t.Context(), f.now) == nil {
		t.Fatal("expected incomplete publication")
	}
	f.failPublish = false
	f.failSend = true
	if e.Run(t.Context(), f.now) == nil {
		t.Fatal("expected incomplete notification")
	}
	f.failSend = false
	runOK(t, f, e)
	runOK(t, f, e)
	if f.calls != 1 || f.publishes != 1 || f.notified["one"] != 1 || f.notified["two"] != 1 {
		t.Fatal(f.notified, f.calls)
	}
}
func TestNoFallbackUntilFirstSuccess(t *testing.T) {
	f, e := fixture()
	f.failCatalog = true
	if e.Run(t.Context(), f.now) == nil || f.calls > 0 {
		t.Fatal("published invalid initial data")
	}
	f.failCatalog = false
	runOK(t, f, e)
	f.failCatalog = true
	f.now = f.now.Add(5 * time.Minute)
	if e.Run(t.Context(), f.now) == nil || !f.status.CatalogStale || f.publishes != 2 || f.status.Status != "operational" {
		t.Fatal("expected degraded catalog and successful probe")
	}
	f.failCatalog = false
	f.now = f.now.Add(5 * time.Minute)
	f.interrupt = true
	if e.Run(t.Context(), f.now) == nil || f.publishes != 2 {
		t.Fatal("published failed probe batch")
	}
	f.interrupt = false
	f.failSave = true
	if e.Run(t.Context(), f.now) == nil || f.publishes != 2 {
		t.Fatal("published uncommitted state")
	}
}

func TestHistoryRetention(t *testing.T) {
	h := History{}
	t0 := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	h.observe(t0, checker.Result{Code: 500, MS: 50})
	now := t0.Add(370 * 24 * time.Hour)
	for i := 300; i >= 0; i-- {
		h.observe(now.Add(time.Duration(-i)*5*time.Minute), checker.Result{Code: 200, MS: 100})
	}
	w := h.windows(now.Unix())
	if len(h.Recent) != 288 || len(h.Days) != 3 || w["year"].Uptime != 100 || w["all"].Uptime >= 100 || w["day"].ResponseTime != 100 || len(w["all"].Points) != 2 {
		t.Fatal(w)
	}
	if w["all"].Uptime != 99.67 {
		t.Fatal("gaps counted as successful observations")
	}
}

func TestBrokenChatDoesNotBlockOtherChats(t *testing.T) {
	f, e := fixture()
	e.Mode = "live"
	f.failSend = true
	for _, code := range []int{200, 502, 200} {
		f.code = code
		if e.Run(t.Context(), f.now) == nil {
			t.Fatal("failed chat should trigger alarm")
		}
		f.now = f.now.Add(5 * time.Minute)
	}
	if f.notified["one"] != 3 || f.notified["two"] != 0 {
		t.Fatal(f.notified)
	}
	f.failSend = false
	runOK(t, f, e)
	runOK(t, f, e)
	if f.notified["one"] != 3 || f.notified["two"] != 3 {
		t.Fatal(f.notified)
	}
}
