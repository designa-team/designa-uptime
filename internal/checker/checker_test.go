package checker

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"sync/atomic"
	"testing"
	"testing/iotest"
	"testing/synctest"
	"time"

	"github.com/designa-team/designa-uptime/internal/endpoints"
)

type roundTrip func(*http.Request) (*http.Response, error)

func (f roundTrip) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func mockChecker(f roundTrip) *Checker {
	c := New()
	c.client.Transport = f
	return c
}

func testSite(slug string) endpoints.Site {
	return endpoints.Site{PK: endpoints.Partition, Slug: slug, Name: slug, Group: "UPA", URL: "https://example.invalid/" + slug, Method: "GET", Enabled: true, MaxAttempts: 3, TimeoutSeconds: 30}
}

func TestHTTPStatusCompatibility(t *testing.T) {
	for _, code := range []int{200, 201, 202, 203, 204, 205, 206, 207, 208, 226, 300, 301, 302, 303, 304, 305, 306, 307, 308} {
		if !accepted(code) {
			t.Errorf("expected success for %d", code)
		}
	}
	for _, code := range []int{0, 101, 209, 225, 227, 299, 309, 400, 404, 429, 500, 502} {
		if accepted(code) {
			t.Errorf("expected failure for %d", code)
		}
	}
}

func TestRetryPolicy(t *testing.T) {
	for _, tc := range []struct {
		name    string
		down    bool
		codes   []int
		elapsed time.Duration
	}{
		{"healthy", false, []int{200}, 0},
		{"transient", false, []int{503, 200}, 2 * time.Second},
		{"third-attempt", false, []int{503, 500, 204}, 12 * time.Second},
		{"confirmed", false, []int{502, 503, 404}, 12 * time.Second},
		{"ongoing", true, []int{503}, 0},
		{"recovered", true, []int{200}, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				calls := 0
				c := mockChecker(func(req *http.Request) (*http.Response, error) {
					if calls >= len(tc.codes) {
						t.Fatalf("extra attempt %d", calls+1)
					}
					code := tc.codes[calls]
					calls++
					if req.Method != "GET" || req.Header.Get("User-Agent") == "" {
						t.Error("request must specify GET and user agent")
					}
					return &http.Response{StatusCode: code, Body: http.NoBody}, nil
				})
				start := time.Now()
				r := c.check(t.Context(), testSite("test"), tc.down)
				last := tc.codes[len(tc.codes)-1]
				if calls != len(tc.codes) || r.Code != last || r.Attempts != calls || r.Up() != accepted(last) || r.MS < 1 || r.At.IsZero() || time.Since(start) != tc.elapsed {
					t.Fatalf("result %+v after %v and %d attempts", r, time.Since(start), calls)
				}
				if !r.Up() && r.Failure != fmt.Sprintf("HTTP %d", last) {
					t.Errorf("unexpected failure: %s", r.Failure)
				}
			})
		})
	}
}

func TestRequestTimeoutBudget(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c := mockChecker(func(req *http.Request) (*http.Response, error) {
			<-req.Context().Done()
			return nil, req.Context().Err()
		})
		start := time.Now()
		r := c.check(t.Context(), testSite("timeout"), false)
		if r.Failure != "timeout" || r.Attempts != 3 || r.MS != 30_000 || time.Since(start) != 102*time.Second {
			t.Fatalf("unexpected timeout %+v after %v", r, time.Since(start))
		}
	})
}

func TestNetworkFailures(t *testing.T) {
	for name, failure := range map[string]error{
		"dns":     &net.DNSError{Err: "not found", Name: "example.invalid", IsNotFound: true},
		"tls":     &tls.CertificateVerificationError{Err: errors.New("untrusted certificate")},
		"network": errors.New("connection refused"),
	} {
		c := mockChecker(func(*http.Request) (*http.Response, error) { return nil, failure })
		r := c.once(t.Context(), testSite(name))
		if r.Up() || r.Code != 0 || r.Failure != name {
			t.Errorf("expected %s, got %+v", name, r)
		}
	}
	// A 200 whose body was interrupted must not count as healthy.
	c := mockChecker(func(*http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: 200, Body: io.NopCloser(iotest.ErrReader(io.ErrUnexpectedEOF))}, nil
	})
	if r := c.once(t.Context(), testSite("incomplete")); r.Up() || r.Code != 0 || r.Failure != "network" {
		t.Fatalf("%+v", r)
	}
}

func TestRedirectPolicy(t *testing.T) {
	for _, tc := range []struct {
		target              string
		redirects, requests int
		failure             string
	}{
		{"/next", 3, 4, ""},
		{"/next", 4, 4, "redirect"},
		{"https://user:pw@example.invalid/", 1, 1, "redirect"},
		{"ftp://example.invalid/", 1, 1, "redirect"},
		{"http://127.0.0.1:0/internal", 1, 2, "network"},
	} {
		requests := 0
		c := New()
		base := c.client.Transport
		c.client.Transport = roundTrip(func(req *http.Request) (*http.Response, error) {
			requests++
			if req.URL.Hostname() == "127.0.0.1" {
				return base.RoundTrip(req)
			}
			if requests > tc.redirects {
				return &http.Response{StatusCode: 200, Body: http.NoBody}, nil
			}
			return &http.Response{StatusCode: 302, Header: http.Header{"Location": {tc.target}}, Body: http.NoBody}, nil
		})
		r := c.once(t.Context(), testSite("redirect"))
		if r.Failure != tc.failure || requests != tc.requests {
			t.Errorf("%d redirects to %s: %+v after %d requests", tc.redirects, tc.target, r, requests)
		}
	}
}

func TestPublicDestinations(t *testing.T) {
	for _, addr := range []string{"127.0.0.1", "169.254.169.254", "192.168.1.10", "10.0.0.1", "100.64.0.1", "::1", "::ffff:127.0.0.1", "fc00::1", "fe80::1", "64:ff9b::a00:1", "2002::1", "224.0.0.1", "0.0.0.0"} {
		if public(netip.MustParseAddr(addr)) {
			t.Errorf("unexpected public address %s", addr)
		}
	}
	for _, addr := range []string{"1.1.1.1", "2606:4700:4700::1111"} {
		if !public(netip.MustParseAddr(addr)) {
			t.Errorf("public address blocked %s", addr)
		}
	}
}

func TestCheckParallelism(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var active, started atomic.Int32
		c := mockChecker(func(req *http.Request) (*http.Response, error) {
			started.Add(1)
			if active.Add(1) > 50 {
				t.Error("more than 50 simultaneous checks")
			}
			defer active.Add(-1)
			time.Sleep(time.Second)
			return &http.Response{StatusCode: 200, Body: http.NoBody}, nil
		})
		sites := []endpoints.Site{testSite("disabled")}
		sites[0].Enabled = false
		for i := range 51 {
			sites = append(sites, testSite(fmt.Sprint(i)))
		}
		start := time.Now()
		results, err := c.Run(t.Context(), sites, nil)
		if err != nil || started.Load() != 51 || len(results) != 51 || time.Since(start) != 2*time.Second {
			t.Fatalf("expected two waves of checks, got %v checks in %v, error %v", started.Load(), time.Since(start), err)
		}
		if _, checked := results["disabled"]; checked {
			t.Error("checked disabled site")
		}
	})
}

func TestInvalidBatchDoesNotStartWorkers(t *testing.T) {
	c := mockChecker(func(*http.Request) (*http.Response, error) {
		t.Error("request made before validating all sites")
		return nil, errors.New("unexpected request")
	})
	if _, err := c.Run(t.Context(), []endpoints.Site{testSite("first"), testSite("bad slug")}, nil); err == nil {
		t.Fatal("invalid input accepted")
	}
}

func TestCancellationWithFullWorkerPool(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		var active atomic.Int32
		c := mockChecker(func(req *http.Request) (*http.Response, error) {
			active.Add(1)
			defer active.Add(-1)
			<-req.Context().Done()
			return nil, req.Context().Err()
		})
		var sites []endpoints.Site
		for i := range 51 {
			sites = append(sites, testSite(fmt.Sprint(i)))
		}
		done := make(chan error, 1)
		go func() { _, err := c.Run(ctx, sites, nil); done <- err }()
		synctest.Wait()
		if active.Load() != 50 {
			t.Fatalf("unexpected worker count %d", active.Load())
		}
		cancel()
		if err := <-done; !errors.Is(err, context.Canceled) || active.Load() != 0 {
			t.Fatalf("unexpected cancellation %v, active workers %d", err, active.Load())
		}
	})
}

func TestCancelDuringRetry(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		var attempts atomic.Int32
		c := mockChecker(func(req *http.Request) (*http.Response, error) {
			attempts.Add(1)
			return &http.Response{StatusCode: 500, Body: http.NoBody}, nil
		})
		done := make(chan error, 1)
		go func() { _, err := c.Run(ctx, []endpoints.Site{testSite("test")}, nil); done <- err }()
		synctest.Wait()
		cancel()
		if err := <-done; !errors.Is(err, context.Canceled) || attempts.Load() != 1 {
			t.Fatalf("wanted cancellation after first request, got %d requests and %v", attempts.Load(), err)
		}
	})
}
