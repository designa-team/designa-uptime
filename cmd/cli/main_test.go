package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"maps"
	"os"
	"strings"
	"testing"

	"github.com/designa-team/designa-uptime/internal/endpoints"
)

func TestOfflineSeed(t *testing.T) {
	t.Setenv("AWS_PROFILE", "no-existe")
	var out bytes.Buffer
	file := "../../seed/sites.json"
	if err := run(t.Context(), []string{"sites", "seed", "--dry-run", "--file", file}, &out); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "50 sitios válidos") {
		t.Fatal(out.String())
	}
	raw, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	var sites []endpoints.Site
	if err = json.Unmarshal(raw, &sites); err != nil {
		t.Fatal(err)
	}
	groups := map[string]int{}
	special := map[string]string{}
	for _, s := range sites {
		groups[s.Group]++
		if s.Order != groups[s.Group] || s.NodeName != "" || s.NodeAlias != "" || !s.Enabled || s.MaxAttempts != 3 || s.TimeoutSeconds != 30 {
			t.Errorf("unexpected defaults: %+v", s)
		}
		if strings.HasPrefix(s.URL, "http://") || strings.Contains(s.URL, "?") {
			special[s.Slug] = s.URL
		}
	}
	if !maps.Equal(groups, map[string]int{"UPA": 9, "IEEC": 14, "Prosinergia": 4, "Causa Natura": 5, "Designa": 6, "Otros": 12}) {
		t.Fatal(groups)
	}
	if !maps.Equal(special, map[string]string{
		"sive-ram-api":   "http://sive-ram-api.designa.mx/api/v1/health",
		"unete-prod-web": "http://terminos.designa.mx",
		"sonar-qube":     "https://sonar.designa.mx/sessions/new?return_to=%2F",
	}) {
		t.Fatal(special)
	}
}

type fakeCatalog struct{ sites []endpoints.Site }

func (c *fakeCatalog) List(context.Context) ([]endpoints.Site, error) { return c.sites, nil }
func (c *fakeCatalog) Add(_ context.Context, s endpoints.Site) error {
	c.sites = append(c.sites, s)
	return nil
}
func (c *fakeCatalog) Update(_ context.Context, slug string, edit func(*endpoints.Site) error) error {
	for i, s := range c.sites {
		if slug != s.Slug {
			continue
		}
		if err := edit(&s); err != nil {
			return err
		}
		if err := s.Validate(); err != nil {
			return err
		}
		c.sites[i] = s
		return nil
	}
	return errors.New("missing slug")
}

func TestCommands(t *testing.T) {
	var out bytes.Buffer
	c := &fakeCatalog{}
	cmd := func(args ...string) {
		t.Helper()
		out.Reset()
		if err := manage(t.Context(), c, args[0], args[1:], &out); err != nil {
			t.Fatal(err)
		}
	}
	cmd("add", "--name", "UPA TITULACIÓN", "--url", "https://titulacion.upa.edu.mx/", "--group", "UPA")
	cmd("add", "--name", "Otro", "--url", "https://example.com/", "--group", "Otros")
	cmd("update", "upa-titulacion", "--node-name", "interno", "--node-alias", "nodo-01")
	cmd("disable", "upa-titulacion")
	cmd("list", "--group", "upa", "--node", "nodo-01", "--json")
	var result []endpoints.Site
	if err := json.Unmarshal(out.Bytes(), &result); err != nil {
		t.Fatal(err)
	}
	if len(result) != 1 || result[0].NodeName != "interno" || result[0].Enabled || result[0].TimeoutSeconds != 30 || result[0].MaxAttempts != 3 || result[0].Method != "GET" || result[0].Name != "UPA TITULACIÓN" {
		t.Fatalf("unexpected filtered sites: %v", result)
	}
	cmd("enable", "upa-titulacion")
	cmd("list", "--node", "interno")
	if !strings.Contains(out.String(), "nodo-01") || strings.Contains(out.String(), "Otro") || !c.sites[0].Enabled {
		t.Fatal(out.String())
	}
	for _, args := range [][]string{{"add", "--name", "Falta URL"}, {"update", "upa-titulacion", "--slug", "changed"}, {"update", "upa-titulacion", "--max-attempts", "4"}, {"disable"}, {"enable", "one", "two"}} {
		if err := manage(t.Context(), c, args[0], args[1:], &out); err == nil {
			t.Errorf("accepted %v", args)
		}
	}
}
