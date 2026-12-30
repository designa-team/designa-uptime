// Package checker checks public HTTP endpoints. It never persists response bodies.
package checker

import (
	"context"
	"crypto/tls"
	"errors"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strconv"
	"sync"
	"time"

	"github.com/designa-team/designa-uptime/internal/endpoints"
)

type Result struct {
	Code     int       `json:"httpCode"`
	MS       int       `json:"responseTime"`
	Failure  string    `json:"failure,omitempty"`
	Attempts int       `json:"attempts"`
	At       time.Time `json:"checkedAt"`
}

func (r Result) Up() bool { return r.Failure == "" && accepted(r.Code) }
func accepted(c int) bool { return (c >= 200 && c <= 208) || c == 226 || (c >= 300 && c <= 308) }

var errRedirect = errors.New("invalid redirect")
var excluded = []netip.Prefix{
	netip.MustParsePrefix("0.0.0.0/8"), netip.MustParsePrefix("100.64.0.0/10"),
	netip.MustParsePrefix("192.0.0.0/24"), netip.MustParsePrefix("198.18.0.0/15"),
	netip.MustParsePrefix("240.0.0.0/4"), netip.MustParsePrefix("64:ff9b::/96"),
	netip.MustParsePrefix("64:ff9b:1::/48"), netip.MustParsePrefix("2002::/16"),
}

func public(ip netip.Addr) bool {
	ip = ip.Unmap()
	if !ip.IsGlobalUnicast() || ip.IsPrivate() || ip.Zone() != "" {
		return false
	}
	for _, p := range excluded {
		if p.Contains(ip) {
			return false
		}
	}
	return true
}

// Resolve once, then connect to that exact address, including after a redirect.
func dialPublic(ctx context.Context, network, addr string) (net.Conn, error) {
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		return nil, err
	}
	ips, err := net.DefaultResolver.LookupNetIP(ctx, "ip", host)
	if err != nil {
		return nil, err
	}
	var d net.Dialer
	for _, ip := range ips {
		if !public(ip) {
			continue
		}
		var c net.Conn
		c, err = d.DialContext(ctx, network, net.JoinHostPort(ip.String(), port))
		if err == nil {
			return c, nil
		}
	}
	if err == nil {
		err = errors.New("no public address")
	}
	return nil, err
}

func redirect(req *http.Request, via []*http.Request) error {
	if len(via) > 3 || req.URL.User != nil || (req.URL.Scheme != "https" && req.URL.Scheme != "http") {
		return errRedirect
	}
	return nil
}

type Checker struct {
	client *http.Client
	delay  func(context.Context, time.Duration) error
}

func New() *Checker {
	return &Checker{
		client: &http.Client{Transport: &http.Transport{DialContext: dialPublic, DisableKeepAlives: true, DisableCompression: true}, CheckRedirect: redirect},
		delay: func(ctx context.Context, d time.Duration) error {
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(d):
				return nil
			}
		},
	}
}

func failure(err error) string {
	var dns *net.DNSError
	var cert *tls.CertificateVerificationError
	var transport *url.Error
	switch {
	case errors.Is(err, context.DeadlineExceeded):
		return "timeout"
	case errors.Is(err, errRedirect):
		return "redirect"
	case errors.As(err, &dns):
		return "dns"
	case errors.As(err, &cert):
		return "tls"
	case errors.As(err, &transport) && transport.Timeout():
		return "timeout"
	default:
		return "network"
	}
}

func (c *Checker) once(ctx context.Context, s endpoints.Site) Result {
	ctx, cancel := context.WithTimeout(ctx, time.Duration(s.TimeoutSeconds)*time.Second)
	defer cancel()
	r := Result{}
	start := time.Now()
	req, err := http.NewRequestWithContext(ctx, s.Method, s.URL, nil)
	if err == nil {
		req.Header.Set("User-Agent", "Monitor-Designa/1.0")
		var res *http.Response
		res, err = c.client.Do(req)
		if err == nil {
			r.Code = res.StatusCode
			_, err = io.Copy(io.Discard, res.Body)
			res.Body.Close()
		}
	}
	r.At = time.Now().UTC()
	r.MS = max(1, int(time.Since(start).Milliseconds()))
	if err != nil {
		r.Failure = failure(err)
		r.Code = 0
	} else if !accepted(r.Code) {
		r.Failure = "HTTP " + strconv.Itoa(r.Code)
	}
	return r
}

func (c *Checker) check(ctx context.Context, s endpoints.Site, down bool) Result {
	attempts := s.MaxAttempts
	if down {
		attempts = 1
	}
	var result Result
	for i := 0; i < attempts; i++ {
		if i > 0 {
			if c.delay(ctx, []time.Duration{2 * time.Second, 10 * time.Second}[i-1]) != nil {
				break
			}
		}
		result = c.once(ctx, s)
		result.Attempts = i + 1
		if result.Up() || ctx.Err() != nil {
			break
		}
	}
	return result
}

// An interrupted round must not turn a runtime failure into site outages.
func (c *Checker) Run(ctx context.Context, sites []endpoints.Site, down map[string]bool) (map[string]Result, error) {
	if err := endpoints.Validate(sites); err != nil {
		return nil, err
	}
	results := make(map[string]Result, len(sites))
	sem := make(chan struct{}, 50)
	var mu sync.Mutex
	var wg sync.WaitGroup
	for _, s := range sites {
		if !s.Enabled {
			continue
		}
		select {
		case sem <- struct{}{}:
		case <-ctx.Done():
			wg.Wait()
			return nil, ctx.Err()
		}
		wg.Go(func() {
			defer func() { <-sem }()
			r := c.check(ctx, s, down[s.Slug])
			mu.Lock()
			results[s.Slug] = r
			mu.Unlock()
		})
	}
	wg.Wait()
	return results, ctx.Err()
}
