package storage

import (
	"bytes"
	"compress/gzip"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"sync"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/aws/smithy-go"

	"github.com/designa-team/designa-uptime/internal/checker"
	"github.com/designa-team/designa-uptime/internal/endpoints"
	"github.com/designa-team/designa-uptime/internal/monitor"
)

type storedObject struct {
	body                         []byte
	etag, encoding, cacheControl string
}

// Use the real SDK's request serialization, compression handling and error
// decoding without loading credentials or contacting an AWS service.
func testStore(t *testing.T, handler http.HandlerFunc) S3 {
	t.Helper()
	server := httptest.NewServer(handler)
	t.Cleanup(server.Close)
	return S3{
		Client: s3.New(s3.Options{
			Credentials: aws.AnonymousCredentials{}, Region: "mx-central-1",
			BaseEndpoint: aws.String(server.URL), UsePathStyle: true,
			HTTPClient: server.Client(), RetryMaxAttempts: 1,
		}),
		StateBucket: "private-state",
		SiteBucket:  "public-site",
	}
}

func fakeS3(t *testing.T) (S3, func(string) storedObject) {
	t.Helper()
	var mu sync.Mutex
	objects := map[string]storedObject{}
	version := 0
	get := func(key string) storedObject {
		mu.Lock()
		defer mu.Unlock()
		return objects[key]
	}
	store := testStore(t, func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		obj, exists := objects[r.URL.Path]
		switch r.Method {
		case "GET":
			if !exists {
				w.WriteHeader(http.StatusNotFound)
				fmt.Fprint(w, "<Error><Code>NoSuchKey</Code></Error>")
				return
			}
			w.Header().Set("Content-Type", "application/json")
			w.Header().Set("Content-Encoding", obj.encoding)
			w.Header().Set("ETag", obj.etag)
			w.Write(obj.body)
		case "PUT":
			if r.Header.Get("Content-Type") != "application/json" {
				t.Errorf("unexpected Content-Type for %s", r.URL.Path)
			}
			match := r.Header.Get("If-Match")
			if (r.Header.Get("If-None-Match") == "*" && exists) || (match != "" && match != obj.etag) {
				w.WriteHeader(http.StatusPreconditionFailed)
				fmt.Fprint(w, "<Error><Code>PreconditionFailed</Code></Error>")
				return
			}
			body, err := io.ReadAll(r.Body)
			if err != nil {
				t.Error(err)
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			version++
			etag := fmt.Sprintf(`"v%d"`, version)
			objects[r.URL.Path] = storedObject{
				body: body, etag: etag, encoding: r.Header.Get("Content-Encoding"),
				cacheControl: r.Header.Get("Cache-Control"),
			}
			w.Header().Set("ETag", etag)
		default:
			t.Errorf("unexpected method %s", r.Method)
			w.WriteHeader(http.StatusMethodNotAllowed)
		}
	})
	return store, get
}

func checkpoint() monitor.State {
	at := time.Date(2026, 12, 29, 12, 0, 0, 0, time.UTC)
	return monitor.State{
		Round: at, Updated: at, Mode: "live", PublishPending: true,
		Catalog: []endpoints.Site{{
			Slug: "upa", Name: "UPA", Group: "UPA", Enabled: true,
			NodeName: "private-host", NodeAlias: "nodo-01", URL: "https://private.example/",
		}},
		History: map[string]*monitor.History{"upa": {Last: checker.Result{At: at, Code: 200, MS: 17}}},
		Pending: []monitor.Batch{{Text: "private-message", Sent: map[string]bool{"private-chat": true}}},
	}
}

func TestS3CheckpointRoundTripAndConditionalWrites(t *testing.T) {
	s, get := fakeS3(t)
	ctx := t.Context()
	if initial, tag, err := s.Load(ctx); err != nil || tag != "" || !initial.Round.IsZero() {
		t.Fatalf("missing checkpoint: state=%+v tag=%q err=%v", initial, tag, err)
	}
	want := checkpoint()
	tag, err := s.Save(ctx, &want, "")
	if err != nil || tag == "" {
		t.Fatalf("create checkpoint: tag=%q err=%v", tag, err)
	}
	obj := get("/private-state/state.json")
	if obj.encoding != "gzip" || !bytes.HasPrefix(obj.body, []byte{0x1f, 0x8b}) || obj.etag != tag {
		t.Fatal("checkpoint must be a gzip object with the returned ETag")
	}
	got, loadedTag, err := s.Load(ctx)
	if err != nil || !reflect.DeepEqual(got, want) || loadedTag != tag {
		t.Fatalf("load checkpoint: state=%+v tag=%q err=%v", got, loadedTag, err)
	}
	want.PublishPending = false
	next, err := s.Save(ctx, &want, loadedTag)
	if err != nil || next == tag {
		t.Fatalf("update checkpoint: tag=%q err=%v", next, err)
	}
	for _, stale := range []string{"", tag} {
		_, err := s.Save(ctx, &got, stale)
		var api smithy.APIError
		if !errors.As(err, &api) || api.ErrorCode() != "PreconditionFailed" {
			t.Fatalf("expected write conflict for tag %q, got %v", stale, err)
		}
	}
	current, currentTag, err := s.Load(ctx)
	if err != nil || currentTag != next || !reflect.DeepEqual(current, want) {
		t.Fatalf("conflicting write replaced current state: tag=%q err=%v", currentTag, err)
	}
}

func TestS3ArchiveIsWriteOnce(t *testing.T) {
	s, get := fakeS3(t)
	const key = "samples/2026-12-29/1200.json"
	for _, value := range []string{"first", "retry"} {
		if err := s.Archive(t.Context(), key, value); err != nil {
			t.Fatal(err)
		}
	}
	if got := string(get("/private-state/" + key).body); got != `"first"` {
		t.Fatalf("first sample was not retained: %s", got)
	}
}

func TestS3PublicStatus(t *testing.T) {
	s, get := fakeS3(t)
	state := checkpoint()
	for _, mode := range []string{"pilot", "live"} {
		state.Mode = mode
		if err := s.Publish(t.Context(), state.Public()); err != nil {
			t.Fatal(err)
		}
		obj := get("/public-site/status.json")
		if obj.cacheControl != "public, max-age=60" || !json.Valid(obj.body) {
			t.Fatalf("invalid public snapshot or cache policy: %q", obj.cacheControl)
		}
		if !bytes.Contains(obj.body, []byte(`"mode":"`+mode+`"`)) || !bytes.Contains(obj.body, []byte(`"nodeAlias":"nodo-01"`)) || bytes.Contains(obj.body, []byte("private")) {
			t.Fatalf("public projection contains private data or outdated fields: %s", obj.body)
		}
	}
}

func TestS3DoesNotMaskAccessDenied(t *testing.T) {
	s := testStore(t, func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusForbidden)
		fmt.Fprint(w, "<Error><Code>AccessDenied</Code></Error>")
	})
	if _, _, err := s.Load(t.Context()); err == nil {
		t.Fatal("access denied must not be treated as an empty checkpoint")
	}
	if err := s.Archive(t.Context(), "days/example.json", "data"); err == nil {
		t.Fatal("access denied must not be treated as a successful retry")
	}
}

func TestS3RejectsInvalidCheckpoint(t *testing.T) {
	const valid = `{"Round":"2026-12-29T12:00:00Z"}`
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	if _, err := io.WriteString(gz, valid); err != nil {
		t.Fatal(err)
	}
	if err := gz.Close(); err != nil {
		t.Fatal(err)
	}
	// The complete JSON value can be decoded before the trailer is checked.
	buf.Bytes()[buf.Len()-8] ^= 1
	for _, tc := range []struct {
		name, body, etag, encoding string
	}{
		{"missing tag", valid, "", ""},
		{"missing round", "{}", `"v1"`, ""},
		{"invalid JSON", "{", `"v1"`, ""},
		{"trailing JSON", valid + " {}", `"v1"`, ""},
		{"invalid gzip", valid, `"v1"`, "gzip"},
		{"gzip checksum mismatch", buf.String(), `"v1"`, "gzip"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := testStore(t, func(w http.ResponseWriter, r *http.Request) {
				if tc.etag != "" {
					w.Header().Set("ETag", tc.etag)
				}
				if tc.encoding != "" {
					w.Header().Set("Content-Encoding", tc.encoding)
				}
				io.WriteString(w, tc.body)
			})
			if _, _, err := s.Load(t.Context()); err == nil {
				t.Fatal("loaded invalid checkpoint")
			}
		})
	}
}
