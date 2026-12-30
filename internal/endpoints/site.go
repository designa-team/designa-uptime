// Package endpoints owns the private monitoring catalog. Do not expose Site in
// the public API: it includes server names and the unredacted source URL.
package endpoints

import (
	"fmt"
	"net/netip"
	"net/url"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"unicode"
)

const Partition = "ENDPOINT"

type Site struct {
	PK             string `dynamodbav:"pk" json:"pk"`
	Slug           string `dynamodbav:"slug" json:"slug"`
	Name           string `dynamodbav:"name" json:"name"`
	URL            string `dynamodbav:"url" json:"url"`
	Group          string `dynamodbav:"group" json:"group"`
	NodeName       string `dynamodbav:"nodeName" json:"nodeName"`
	NodeAlias      string `dynamodbav:"nodeAlias" json:"nodeAlias"`
	Enabled        bool   `dynamodbav:"enabled" json:"enabled"`
	Method         string `dynamodbav:"method" json:"method"`
	TimeoutSeconds int    `dynamodbav:"timeoutSeconds" json:"timeoutSeconds"`
	MaxAttempts    int    `dynamodbav:"maxAttempts" json:"maxAttempts"`
	Order          int    `dynamodbav:"order" json:"order"`
}

var (
	slugSyntax  = regexp.MustCompile(`^[a-z0-9]+(-[a-z0-9]+)*$`)
	aliasSyntax = regexp.MustCompile(`^[a-zA-Z0-9]+(-[a-zA-Z0-9]+)*$`)
)

func validText(s string) bool {
	return len(s) <= 180 && strings.TrimSpace(s) == s && strings.IndexFunc(s, unicode.IsControl) == -1
}

func (s Site) Validate() error {
	switch {
	case s.PK != Partition:
		return fmt.Errorf("pk debe ser %s", Partition)
	case !slugSyntax.MatchString(s.Slug) || len(s.Slug) > 120:
		return fmt.Errorf("slug inválido, usa minúsculas, dígitos y guiones")
	case s.Name == "" || s.Group == "" || !validText(s.Name) || !validText(s.Group) || !validText(s.NodeName):
		return fmt.Errorf("nombre y grupo obligatorios, textos de hasta 180 bytes sin espacios en los extremos ni caracteres de control")
	case s.NodeAlias != "" && (!aliasSyntax.MatchString(s.NodeAlias) || len(s.NodeAlias) > 64):
		return fmt.Errorf("el alias público debe usar letras, números y guiones, por ejemplo nodo-01")
	case s.NodeAlias != "" && strings.EqualFold(s.NodeAlias, s.NodeName):
		return fmt.Errorf("el alias público debe ser diferente del nombre del servidor")
	case s.Order < 0:
		return fmt.Errorf("order debe ser positivo o cero")
	case s.Method != "GET":
		return fmt.Errorf("el método debe ser GET")
	case s.TimeoutSeconds < 1 || s.TimeoutSeconds > 30:
		return fmt.Errorf("timeoutSeconds debe estar entre 1 y 30")
	case s.MaxAttempts < 1 || s.MaxAttempts > 3:
		return fmt.Errorf("maxAttempts debe estar entre 1 y 3")
	}
	u, err := url.Parse(s.URL)
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Hostname() == "" || u.User != nil || strings.ContainsAny(s.URL, " #") {
		return fmt.Errorf("usa una URL HTTP o HTTPS completa sin credenciales, espacios ni fragmentos")
	}
	host := strings.TrimSuffix(strings.ToLower(u.Hostname()), ".")
	addr, err := netip.ParseAddr(host)
	if host == "localhost" || strings.HasSuffix(host, ".localhost") || (err == nil && (!addr.IsGlobalUnicast() || addr.IsPrivate())) {
		return fmt.Errorf("la URL debe ser pública")
	}
	if port := u.Port(); port != "" {
		if p, e := strconv.ParseUint(port, 10, 16); e != nil || p == 0 {
			return fmt.Errorf("puerto inválido")
		}
	}
	return nil
}

// Validate checks the complete catalog before a seed, an edit or a monitoring
// run, including changes made directly from the DynamoDB console.
func Validate(sites []Site) error {
	seen := map[string]bool{}
	privateNames := map[string]bool{}
	for _, s := range sites {
		if s.NodeName != "" {
			privateNames[strings.ToLower(s.NodeName)] = true
		}
	}
	nodes, aliases := map[string]string{}, map[string]string{}
	for _, s := range sites {
		if err := s.Validate(); err != nil {
			return fmt.Errorf("sitio %q: %w", s.Slug, err)
		}
		if seen[s.Slug] {
			return fmt.Errorf("slug duplicado %q", s.Slug)
		}
		seen[s.Slug] = true
		if privateNames[strings.ToLower(s.NodeAlias)] {
			return fmt.Errorf("el alias de %q coincide con el nombre privado de otro servidor", s.Slug)
		}
		if s.NodeName != "" && s.NodeAlias != "" {
			name, alias := strings.ToLower(s.NodeName), strings.ToLower(s.NodeAlias)
			if (nodes[name] != "" && nodes[name] != alias) || (aliases[alias] != "" && aliases[alias] != name) {
				return fmt.Errorf("el alias y el servidor de %q no coinciden con los otros sitios", s.Slug)
			}
			nodes[name], aliases[alias] = alias, name
		}
	}
	return nil
}

func sortSites(sites []Site) {
	priority := map[string]int{"UPA": 1, "IEEC": 2, "Causa Natura": 3, "Prosinergia": 4, "Designa": 5, "Otros": 6}
	sort.Slice(sites, func(i, j int) bool {
		a, b := sites[i], sites[j]
		if a.Group != b.Group {
			x, y := priority[a.Group], priority[b.Group]
			if x != y {
				return x != 0 && (y == 0 || x < y)
			}
			return a.Group < b.Group
		}
		if a.Order != b.Order {
			return a.Order < b.Order
		}
		return a.Slug < b.Slug
	})
}
