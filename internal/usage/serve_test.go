package usage

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jdziat/llm-usage-tracker/pkg/core"
)

const testBindHost = "127.0.0.1"

// loopbackReq builds a request with a loopback Host so it passes the
// DNS-rebinding host guard (httptest defaults Host to "example.com").
func loopbackReq(method, target string) *http.Request {
	r := httptest.NewRequest(method, target, nil)
	r.Host = testBindHost
	return r
}

func TestServeAPIUsageJSON(t *testing.T) {
	handler := newServeHandler(testServeQuery(t), RenderOptions{refreshInterval: 5 * time.Second}, testBindHost, io.Discard)
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, loopbackReq(http.MethodGet, "/api/usage"))

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", rec.Code, rec.Body.String())
	}
	if got := rec.Header().Get("Content-Type"); got != "application/json" {
		t.Fatalf("content-type = %q, want application/json", got)
	}
	var out struct {
		View   string           `json:"view"`
		Data   []map[string]any `json:"data"`
		Totals map[string]any   `json:"totals"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatalf("invalid JSON: %v\n%s", err, rec.Body.String())
	}
	if out.View != "daily" {
		t.Fatalf("view = %q, want daily", out.View)
	}
	if len(out.Data) != 2 {
		t.Fatalf("data rows = %d, want 2; body = %s", len(out.Data), rec.Body.String())
	}
	if out.Totals == nil {
		t.Fatalf("totals missing in body: %s", rec.Body.String())
	}
}

func TestServeHTMLAndHealthz(t *testing.T) {
	handler := newServeHandler(testServeQuery(t), RenderOptions{refreshInterval: 3 * time.Second}, testBindHost, io.Discard)

	health := httptest.NewRecorder()
	handler.ServeHTTP(health, loopbackReq(http.MethodGet, "/healthz"))
	if health.Code != http.StatusOK {
		t.Fatalf("health status = %d, body = %s", health.Code, health.Body.String())
	}
	if strings.TrimSpace(health.Body.String()) != `{"status":"ok"}` {
		t.Fatalf("health body = %q", health.Body.String())
	}

	page := httptest.NewRecorder()
	handler.ServeHTTP(page, loopbackReq(http.MethodGet, "/"))
	if page.Code != http.StatusOK {
		t.Fatalf("page status = %d, body = %s", page.Code, page.Body.String())
	}
	if got := page.Header().Get("Content-Type"); !strings.HasPrefix(got, "text/html") {
		t.Fatalf("content-type = %q, want text/html", got)
	}
	body := page.Body.String()
	for _, want := range []string{"Coding Agent Usage Report", `<meta http-equiv="refresh" content="3">`, "<table"} {
		if !strings.Contains(body, want) {
			t.Fatalf("page missing %q:\n%s", want, body)
		}
	}
}

func TestServeQueryParamOverride(t *testing.T) {
	handler := newServeHandler(testServeQuery(t), RenderOptions{refreshInterval: 5 * time.Second}, testBindHost, io.Discard)
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, loopbackReq(http.MethodGet, "/api/usage?since=2026-05-19&view=summary&by=source"))

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", rec.Code, rec.Body.String())
	}
	var out core.Result
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatalf("invalid JSON: %v\n%s", err, rec.Body.String())
	}
	if out.View != "summary" {
		t.Fatalf("view = %q, want summary", out.View)
	}
	if len(out.Rows) != 1 {
		t.Fatalf("rows = %d, want 1; body = %s", len(out.Rows), rec.Body.String())
	}
	if out.Rows[0].Key != "claude" {
		t.Fatalf("row key = %q, want claude", out.Rows[0].Key)
	}
	if out.Totals.Input != 30 {
		t.Fatalf("total input = %d, want 30", out.Totals.Input)
	}
}

func TestServeBadParamDoesNotPanic(t *testing.T) {
	handler := newServeHandler(testServeQuery(t), RenderOptions{refreshInterval: 5 * time.Second}, testBindHost, io.Discard)
	for _, path := range []string{"/api/usage?view=bogus", "/?top=bad"} {
		t.Run(path, func(t *testing.T) {
			rec := httptest.NewRecorder()
			handler.ServeHTTP(rec, loopbackReq(http.MethodGet, path))
			if rec.Code != http.StatusBadRequest {
				t.Fatalf("status = %d, want 400; body = %s", rec.Code, rec.Body.String())
			}
			if strings.TrimSpace(rec.Body.String()) == "" {
				t.Fatal("empty error response")
			}
		})
	}
}

// TestServeRejectsRebindingHost verifies the DNS-rebinding guard: a request
// whose Host is not loopback (or the bind host) is forbidden.
func TestServeRejectsRebindingHost(t *testing.T) {
	handler := newServeHandler(testServeQuery(t), RenderOptions{refreshInterval: 5 * time.Second}, testBindHost, io.Discard)
	req := httptest.NewRequest(http.MethodGet, "/api/usage", nil)
	req.Host = "evil.example.com"
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("non-loopback Host status = %d, want 403", rec.Code)
	}
}

// TestServeIgnoresPathOverride verifies that filesystem-path query params
// cannot repoint the scan roots. Pointing claude-path at a bogus dir must not
// change what is scanned: the response still reflects the launch-time root,
// proving the param is ignored (no arbitrary-directory read).
func TestServeIgnoresPathOverride(t *testing.T) {
	handler := newServeHandler(testServeQuery(t), RenderOptions{refreshInterval: 5 * time.Second}, testBindHost, io.Discard)
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, loopbackReq(http.MethodGet, "/api/usage?claude-path=/nonexistent-dir&path=/etc"))
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", rec.Code, rec.Body.String())
	}
	var out core.Result
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatalf("invalid JSON: %v\n%s", err, rec.Body.String())
	}
	// Still 2 rows from the launch-time fixture root; the path params were ignored.
	if len(out.Rows) != 2 {
		t.Fatalf("rows = %d, want 2 (path override must be ignored); body = %s", len(out.Rows), rec.Body.String())
	}
}

func TestParseArgsServeMode(t *testing.T) {
	q, opts, live, err := parseArgs([]string{"claude", "serve", "--view", "summary", "--port", "9999", "--host", "127.0.0.2"})
	if err != nil {
		t.Fatal(err)
	}
	if live {
		t.Fatal("live = true, want false")
	}
	if !opts.serve {
		t.Fatal("serve mode was not enabled")
	}
	if opts.servePort != 9999 || opts.serveHost != "127.0.0.2" {
		t.Fatalf("serve addr = %s:%d, want 127.0.0.2:9999", opts.serveHost, opts.servePort)
	}
	if len(q.Sources) != 1 || q.Sources[0] != core.SourceClaude {
		t.Fatalf("sources = %v, want claude", q.Sources)
	}
	if q.View != "summary" {
		t.Fatalf("view = %q, want summary", q.View)
	}
}

func TestServeDeduplicatesSourceParam(t *testing.T) {
	var gotSources []string
	handler := newServeHandlerWithLoader(testServeQuery(t), RenderOptions{}, testBindHost, io.Discard, func(_ context.Context, q core.Query) (core.Result, error) {
		gotSources = append([]string(nil), q.Sources...)
		return core.Result{View: q.View}, nil
	})
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, loopbackReq(http.MethodGet, "/api/usage?source=claude,claude,codex,claude,codex,amp"))
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", rec.Code, rec.Body.String())
	}
	want := []string{"claude", "codex", "amp"}
	if !reflect.DeepEqual(gotSources, want) {
		t.Fatalf("sources = %v, want %v", gotSources, want)
	}
}

func TestServeRejectsOversizedFilterParams(t *testing.T) {
	handler := newServeHandlerWithLoader(testServeQuery(t), RenderOptions{}, testBindHost, io.Discard, func(_ context.Context, q core.Query) (core.Result, error) {
		return core.Result{View: q.View}, nil
	})
	longVal := strings.Repeat("a", maxQueryParamBytes+1)
	longSources := strings.Repeat("claude,", 40) + "claude"
	if len(longSources) <= maxQueryParamBytes {
		t.Fatalf("test setup: longSources len = %d", len(longSources))
	}

	cases := []struct {
		name   string
		target string
	}{
		{name: "source", target: "/api/usage?source=" + longSources},
		{name: "project", target: "/api/usage?project=" + longVal},
		{name: "id", target: "/api/usage?id=" + longVal},
		{name: "timezone", target: "/api/usage?timezone=" + longVal},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			rec := httptest.NewRecorder()
			handler.ServeHTTP(rec, loopbackReq(http.MethodGet, tc.target))
			if rec.Code != http.StatusBadRequest {
				t.Fatalf("status = %d, want 400; body = %s", rec.Code, rec.Body.String())
			}
		})
	}

	okRec := httptest.NewRecorder()
	handler.ServeHTTP(okRec, loopbackReq(http.MethodGet, "/api/usage?project="+strings.Repeat("p", maxQueryParamBytes)))
	if okRec.Code != http.StatusOK {
		t.Fatalf("max-length project status = %d, want 200; body = %s", okRec.Code, okRec.Body.String())
	}
}

func TestServeLoadRespectsContextCancellationAndOverload(t *testing.T) {
	srv := newHTTPServer("127.0.0.1:0", http.NotFoundHandler())
	if srv.ReadTimeout != 10*time.Second {
		t.Fatalf("ReadTimeout = %v, want 10s", srv.ReadTimeout)
	}
	if srv.MaxHeaderBytes != 16<<10 {
		t.Fatalf("MaxHeaderBytes = %d, want %d", srv.MaxHeaderBytes, 16<<10)
	}

	started := make(chan struct{}, 4)
	release := make(chan struct{})
	var calls atomic.Int32
	handler := newServeHandlerWithLoader(testServeQuery(t), RenderOptions{}, testBindHost, io.Discard, func(ctx context.Context, q core.Query) (core.Result, error) {
		calls.Add(1)
		started <- struct{}{}
		select {
		case <-release:
			return core.Result{View: q.View}, nil
		case <-ctx.Done():
			return core.Result{}, ctx.Err()
		}
	})

	// Canceled context before semaphore acquire returns immediately without invoking loader.
	canceledCtx, cancel := context.WithCancel(context.Background())
	cancel()
	canceledReq := loopbackReq(http.MethodGet, "/api/usage").WithContext(canceledCtx)
	canceledRec := httptest.NewRecorder()
	handler.ServeHTTP(canceledRec, canceledReq)
	if canceledRec.Code != http.StatusRequestTimeout {
		t.Fatalf("canceled status = %d, want 408; body = %s", canceledRec.Code, canceledRec.Body.String())
	}
	if calls.Load() != 0 {
		t.Fatalf("loader calls after canceled request = %d, want 0", calls.Load())
	}

	// Expired deadline returns 503 without invoking loader.
	expiredCtx, expireCancel := context.WithDeadline(context.Background(), time.Now().Add(-time.Second))
	defer expireCancel()
	expiredReq := loopbackReq(http.MethodGet, "/api/usage").WithContext(expiredCtx)
	expiredRec := httptest.NewRecorder()
	handler.ServeHTTP(expiredRec, expiredReq)
	if expiredRec.Code != http.StatusServiceUnavailable {
		t.Fatalf("expired deadline status = %d, want 503; body = %s", expiredRec.Code, expiredRec.Body.String())
	}
	if calls.Load() != 0 {
		t.Fatalf("loader calls after expired request = %d, want 0", calls.Load())
	}

	// Saturate all 4 semaphore slots and verify the 5th request gets 503 with Retry-After.
	var wg sync.WaitGroup
	codes := make([]int, 4)
	for i := range 4 {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			rec := httptest.NewRecorder()
			handler.ServeHTTP(rec, loopbackReq(http.MethodGet, "/api/usage"))
			codes[idx] = rec.Code
		}(i)
	}
	for range 4 {
		<-started
	}

	busyRec := httptest.NewRecorder()
	handler.ServeHTTP(busyRec, loopbackReq(http.MethodGet, "/api/usage"))
	if busyRec.Code != http.StatusServiceUnavailable {
		t.Fatalf("overload status = %d, want 503; body = %s", busyRec.Code, busyRec.Body.String())
	}
	if got := busyRec.Header().Get("Retry-After"); got != "1" {
		t.Fatalf("Retry-After = %q, want 1", got)
	}

	close(release)
	wg.Wait()
	for i, code := range codes {
		if code != http.StatusOK {
			t.Fatalf("in-flight request %d status = %d, want 200", i, code)
		}
	}
}

func TestServeRejectsCrossOriginRequests(t *testing.T) {
	loader := func(_ context.Context, q core.Query) (core.Result, error) {
		return core.Result{View: q.View}, nil
	}
	loopbackHandler := newServeHandlerWithLoader(testServeQuery(t), RenderOptions{}, testBindHost, io.Discard, loader)
	wildcardV4Handler := newServeHandlerWithLoader(testServeQuery(t), RenderOptions{}, "0.0.0.0", io.Discard, loader)
	wildcardV6Handler := newServeHandlerWithLoader(testServeQuery(t), RenderOptions{}, "::", io.Discard, loader)
	lanHandler := newServeHandlerWithLoader(testServeQuery(t), RenderOptions{}, "192.168.1.10", io.Discard, loader)

	cases := []struct {
		name         string
		handler      http.Handler
		host         string
		origin       string
		secFetchSite string
		wantStatus   int
	}{
		{name: "uppercase localhost host", handler: loopbackHandler, host: "LOCALHOST:8080", wantStatus: http.StatusOK},
		{name: "bare bracketed ipv6 loopback", handler: loopbackHandler, host: "[::1]", wantStatus: http.StatusOK},
		{name: "sec-fetch-site same-origin", handler: loopbackHandler, host: "127.0.0.1:8080", secFetchSite: "same-origin", wantStatus: http.StatusOK},
		{name: "sec-fetch-site same-site", handler: loopbackHandler, host: "127.0.0.1:8080", secFetchSite: "same-site", wantStatus: http.StatusOK},
		{name: "sec-fetch-site none", handler: loopbackHandler, host: "127.0.0.1:8080", secFetchSite: "none", wantStatus: http.StatusOK},
		{name: "sec-fetch-site cross-site rejected", handler: loopbackHandler, host: "127.0.0.1:8080", secFetchSite: "cross-site", wantStatus: http.StatusForbidden},
		{name: "origin null rejected", handler: loopbackHandler, host: "127.0.0.1:8080", origin: "null", wantStatus: http.StatusForbidden},
		{name: "origin cross-origin rejected", handler: loopbackHandler, host: "127.0.0.1:8080", origin: "https://evil.example.com", wantStatus: http.StatusForbidden},
		{name: "origin file scheme rejected", handler: loopbackHandler, host: "127.0.0.1:8080", origin: "file:///etc/passwd", wantStatus: http.StatusForbidden},
		{name: "origin loopback allowed", handler: loopbackHandler, host: "127.0.0.1:8080", origin: "http://127.0.0.1:8080", wantStatus: http.StatusOK},
		{name: "origin localhost allowed", handler: loopbackHandler, host: "127.0.0.1:8080", origin: "http://localhost:3000", wantStatus: http.StatusOK},
		{name: "origin ipv6 loopback allowed", handler: loopbackHandler, host: "[::1]:8080", origin: "http://[::1]:8080", wantStatus: http.StatusOK},
		{name: "wildcard v4 origin rejected", handler: wildcardV4Handler, host: "127.0.0.1:8080", origin: "http://0.0.0.0:8080", wantStatus: http.StatusForbidden},
		{name: "wildcard v4 host rejected", handler: wildcardV4Handler, host: "0.0.0.0:8080", wantStatus: http.StatusForbidden},
		{name: "wildcard v6 origin rejected", handler: wildcardV6Handler, host: "[::1]:8080", origin: "http://[::]:8080", wantStatus: http.StatusForbidden},
		{name: "lan bind host and origin allowed", handler: lanHandler, host: "192.168.1.10:8080", origin: "http://192.168.1.10:8080", wantStatus: http.StatusOK},
		{name: "lan bind foreign origin rejected", handler: lanHandler, host: "192.168.1.10:8080", origin: "http://192.168.1.99:8080", wantStatus: http.StatusForbidden},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodGet, "/api/usage", nil)
			req.Host = tc.host
			if tc.origin != "" {
				req.Header.Set("Origin", tc.origin)
			}
			if tc.secFetchSite != "" {
				req.Header.Set("Sec-Fetch-Site", tc.secFetchSite)
			}
			rec := httptest.NewRecorder()
			tc.handler.ServeHTTP(rec, req)
			if rec.Code != tc.wantStatus {
				t.Fatalf("status = %d, want %d; body = %s", rec.Code, tc.wantStatus, rec.Body.String())
			}
			if got := rec.Header().Get("Vary"); got != "Origin, Sec-Fetch-Site" {
				t.Fatalf("Vary = %q, want Origin, Sec-Fetch-Site", got)
			}
		})
	}
}

func TestServeSecurityHeaders(t *testing.T) {
	handler := newServeHandler(testServeQuery(t), RenderOptions{refreshInterval: 5 * time.Second}, testBindHost, io.Discard)
	wantHTMLCSP := "default-src 'none'; style-src 'unsafe-inline'; base-uri 'none'; form-action 'none'; frame-ancestors 'none'"
	wantJSONCSP := "default-src 'none'; frame-ancestors 'none'"

	cases := []struct {
		name    string
		target  string
		host    string
		wantCSP string
	}{
		{name: "html root", target: "/", host: testBindHost, wantCSP: wantHTMLCSP},
		{name: "api usage", target: "/api/usage", host: testBindHost, wantCSP: wantJSONCSP},
		{name: "healthz", target: "/healthz", host: testBindHost, wantCSP: wantJSONCSP},
		{name: "forbidden host", target: "/api/usage", host: "evil.example.com", wantCSP: wantJSONCSP},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodGet, tc.target, nil)
			req.Host = tc.host
			rec := httptest.NewRecorder()
			handler.ServeHTTP(rec, req)

			checks := map[string]string{
				"X-Content-Type-Options":       "nosniff",
				"X-Frame-Options":              "DENY",
				"Referrer-Policy":              "no-referrer",
				"Cross-Origin-Resource-Policy": "same-origin",
				"Cache-Control":                "no-store",
				"Content-Security-Policy":      tc.wantCSP,
			}
			for header, want := range checks {
				if got := rec.Header().Get(header); got != want {
					t.Errorf("%s = %q, want %q", header, got, want)
				}
			}
		})
	}
}

func TestServeDoesNotLeakInternalPathsInWarningsOrErrors(t *testing.T) {
	fixturePath := "/home/alice/.claude/projects/private.jsonl"

	t.Run("loader error does not leak internal path", func(t *testing.T) {
		var stderr bytes.Buffer
		handler := newServeHandlerWithLoader(testServeQuery(t), RenderOptions{}, testBindHost, &stderr, func(_ context.Context, _ core.Query) (core.Result, error) {
			return core.Result{}, errors.New("open " + fixturePath + ": permission denied")
		})
		for _, target := range []string{"/api/usage", "/"} {
			rec := httptest.NewRecorder()
			handler.ServeHTTP(rec, loopbackReq(http.MethodGet, target))
			if rec.Code != http.StatusInternalServerError {
				t.Fatalf("%s status = %d, want 500", target, rec.Code)
			}
			body := strings.TrimSpace(rec.Body.String())
			if body != "failed to load usage" {
				t.Fatalf("%s body = %q, want %q", target, body, "failed to load usage")
			}
			if strings.Contains(body, fixturePath) || strings.Contains(body, "permission denied") {
				t.Fatalf("%s leaked internal error: %q", target, body)
			}
		}
		if !strings.Contains(stderr.String(), fixturePath) {
			t.Fatalf("stderr did not log internal error: %q", stderr.String())
		}
	})

	t.Run("warnings omitted unless debug enabled", func(t *testing.T) {
		warningLoader := func(_ context.Context, q core.Query) (core.Result, error) {
			return core.Result{
				View:     q.View,
				Warnings: []core.Warning{{Source: "claude", Message: "failed reading " + fixturePath}},
			}, nil
		}

		var stderr bytes.Buffer
		nonDebug := newServeHandlerWithLoader(testServeQuery(t), RenderOptions{Debug: false}, testBindHost, &stderr, warningLoader)
		for _, target := range []string{"/api/usage", "/"} {
			rec := httptest.NewRecorder()
			nonDebug.ServeHTTP(rec, loopbackReq(http.MethodGet, target))
			if rec.Code != http.StatusOK {
				t.Fatalf("%s status = %d, want 200", target, rec.Code)
			}
			body := rec.Body.String()
			if strings.Contains(body, fixturePath) || strings.Contains(body, `"warnings"`) || strings.Contains(body, `<div class="warnings">`) {
				t.Fatalf("%s leaked warning in non-debug response: %s", target, body)
			}
		}
		if !strings.Contains(stderr.String(), fixturePath) {
			t.Fatalf("stderr did not log warning: %q", stderr.String())
		}

		debugHandler := newServeHandlerWithLoader(testServeQuery(t), RenderOptions{Debug: true}, testBindHost, io.Discard, warningLoader)
		for _, target := range []string{"/api/usage", "/"} {
			rec := httptest.NewRecorder()
			debugHandler.ServeHTTP(rec, loopbackReq(http.MethodGet, target))
			if rec.Code != http.StatusOK {
				t.Fatalf("debug %s status = %d, want 200", target, rec.Code)
			}
			if !strings.Contains(rec.Body.String(), fixturePath) {
				t.Fatalf("debug %s missing expected warning: %s", target, rec.Body.String())
			}
		}
	})

	t.Run("invalid timezone does not leak zoneinfo path", func(t *testing.T) {
		handler := newServeHandlerWithLoader(testServeQuery(t), RenderOptions{}, testBindHost, io.Discard, func(_ context.Context, q core.Query) (core.Result, error) {
			return core.Result{View: q.View}, nil
		})
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, loopbackReq(http.MethodGet, "/api/usage?timezone=../../etc/passwd"))
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("status = %d, want 400", rec.Code)
		}
		body := strings.TrimSpace(rec.Body.String())
		if body != "invalid timezone" {
			t.Fatalf("body = %q, want %q", body, "invalid timezone")
		}
	})
}

func testServeQuery(t *testing.T) core.Query {
	t.Helper()
	root := t.TempDir()
	projectDir := filepath.Join(root, "project")
	if err := os.MkdirAll(projectDir, 0o755); err != nil {
		t.Fatal(err)
	}
	data := `{"requestId":"req_1","type":"assistant","timestamp":"2026-05-18T10:00:00Z","cwd":"/work/repo","sessionId":"s1","message":{"role":"assistant","model":"claude-sonnet-4-6","usage":{"input_tokens":10,"cache_creation_input_tokens":2,"cache_read_input_tokens":3,"output_tokens":4,"costUSD":1.25}}}
{"requestId":"req_2","type":"assistant","timestamp":"2026-05-19T10:00:00Z","cwd":"/work/repo","sessionId":"s2","message":{"role":"assistant","model":"claude-sonnet-4-6","usage":{"input_tokens":30,"cache_creation_input_tokens":6,"cache_read_input_tokens":9,"output_tokens":12,"costUSD":2.50}}}
`
	if err := os.WriteFile(filepath.Join(projectDir, "session.jsonl"), []byte(data), 0o644); err != nil {
		t.Fatal(err)
	}
	return core.Query{
		View:          "daily",
		Sources:       []string{core.SourceClaude},
		Location:      time.UTC,
		Order:         "asc",
		Mode:          "display",
		SessionLength: 5 * time.Hour,
		SourcePaths:   map[string][]string{core.SourceClaude: {root}},
		Speed:         "standard",
		StartOfWeek:   "monday",
		By:            "model",
	}
}
