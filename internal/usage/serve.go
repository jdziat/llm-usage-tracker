package usage

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/jdziat/llm-usage-tracker/pkg/core"
)

const maxQueryParamBytes = 256

var errServerBusy = errors.New("server busy")

type serveLoader func(context.Context, core.Query) (core.Result, error)

func serveHTTP(q core.Query, opts RenderOptions, stderr io.Writer) error {
	if stderr == nil {
		stderr = io.Discard
	}
	host := opts.serveHost
	if host == "" {
		// An empty host binds every interface; never do that implicitly.
		host = "127.0.0.1"
	}
	if !isLoopbackHost(host) {
		fmt.Fprintf(stderr, "warning: binding to %s exposes the dashboard beyond this machine: it serves your local usage data with no authentication\n", host)
	}
	addr := net.JoinHostPort(host, strconv.Itoa(opts.servePort))
	// TimeoutHandler caps a single request's wall-clock cost; WriteTimeout sits
	// just above it so the 503 can still be written. The handler itself bounds
	// concurrent disk scans with a semaphore (see newServeHandler).
	srv := newHTTPServer(addr, http.TimeoutHandler(newServeHandler(q, opts, host, stderr), 30*time.Second, "request timed out"))
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		return err
	}
	fmt.Fprintf(stderr, "listening on http://%s  (Ctrl-C to stop)\n", addr)

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	errc := make(chan error, 1)
	go func() {
		errc <- srv.Serve(ln)
	}()

	select {
	case <-ctx.Done():
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := srv.Shutdown(shutdownCtx); err != nil {
			return err
		}
		err := <-errc
		if errors.Is(err, http.ErrServerClosed) {
			return nil
		}
		return err
	case err := <-errc:
		if errors.Is(err, http.ErrServerClosed) {
			return nil
		}
		return err
	}
}

func newHTTPServer(addr string, handler http.Handler) *http.Server {
	return &http.Server{
		Addr:              addr,
		Handler:           handler,
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       10 * time.Second,
		WriteTimeout:      35 * time.Second,
		IdleTimeout:       60 * time.Second,
		MaxHeaderBytes:    16 << 10,
	}
}

func newServeHandler(base core.Query, opts RenderOptions, bindHost string, stderr io.Writer) http.Handler {
	return newServeHandlerWithLoader(base, opts, bindHost, stderr, func(_ context.Context, q core.Query) (core.Result, error) {
		return core.LoadAndAggregate(q, nil)
	})
}

func newServeHandlerWithLoader(base core.Query, opts RenderOptions, bindHost string, stderr io.Writer, loader serveLoader) http.Handler {
	if stderr == nil {
		stderr = io.Discard
	}
	// Bound the number of concurrent disk scans so a burst of requests (e.g.
	// from a browser tab) can't pin CPU/IO walking the user's whole history.
	sem := make(chan struct{}, 4)
	load := func(ctx context.Context, q core.Query) (core.Result, error) {
		if err := ctx.Err(); err != nil {
			return core.Result{}, err
		}
		select {
		case sem <- struct{}{}:
			defer func() { <-sem }()
		case <-ctx.Done():
			return core.Result{}, ctx.Err()
		default:
			return core.Result{}, errServerBusy
		}
		if err := ctx.Err(); err != nil {
			return core.Result{}, err
		}
		return loader(ctx, q)
	}

	mux := http.NewServeMux()
	mux.HandleFunc("/healthz", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprintln(w, `{"status":"ok"}`)
	})
	mux.HandleFunc("/api/usage", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		q, err := serveQuery(base, r.URL.Query())
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		res, err := load(r.Context(), q)
		if err != nil {
			writeLoadError(w, stderr, err)
			return
		}
		filterServeWarnings(&res, opts.Debug, stderr)
		var buf bytes.Buffer
		if err := writeJSON(&buf, res); err != nil {
			fmt.Fprintf(stderr, "serve: encode usage: %v\n", err)
			http.Error(w, "failed to encode usage", http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write(buf.Bytes())
	})
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/" {
			http.NotFound(w, r)
			return
		}
		if r.Method != http.MethodGet {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		q, err := serveQuery(base, r.URL.Query())
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		res, err := load(r.Context(), q)
		if err != nil {
			writeLoadError(w, stderr, err)
			return
		}
		filterServeWarnings(&res, opts.Debug, stderr)
		var buf bytes.Buffer
		htmlOpts := opts
		htmlOpts.Format = "html"
		if err := writeHTML(&buf, title(q), q, htmlOpts, res); err != nil {
			fmt.Fprintf(stderr, "serve: render usage: %v\n", err)
			http.Error(w, "failed to render usage", http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = w.Write(addMetaRefresh(buf.Bytes(), opts.refreshInterval))
	})
	// Host-header allowlist: a loopback bind does not stop DNS rebinding, where
	// a malicious page rebinds its name to 127.0.0.1 and reads the dashboard.
	// Reject any request whose Host isn't loopback or the configured bind host.
	return securityHeaders(hostGuard(mux, bindHost))
}

func writeLoadError(w http.ResponseWriter, stderr io.Writer, err error) {
	switch {
	case errors.Is(err, errServerBusy):
		w.Header().Set("Retry-After", "1")
		http.Error(w, "service unavailable", http.StatusServiceUnavailable)
	case errors.Is(err, context.DeadlineExceeded):
		http.Error(w, "request timed out", http.StatusServiceUnavailable)
	case errors.Is(err, context.Canceled):
		http.Error(w, "request canceled", http.StatusRequestTimeout)
	default:
		fmt.Fprintf(stderr, "serve: load usage: %v\n", err)
		http.Error(w, "failed to load usage", http.StatusInternalServerError)
	}
}

func filterServeWarnings(res *core.Result, debug bool, stderr io.Writer) {
	for _, warning := range res.Warnings {
		fmt.Fprintf(stderr, "serve: warning: %s\n", warningString(warning))
	}
	if !debug {
		res.Warnings = nil
	}
}

func securityHeaders(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("X-Frame-Options", "DENY")
		h.Set("Referrer-Policy", "no-referrer")
		h.Set("Cross-Origin-Resource-Policy", "same-origin")
		h.Set("Cache-Control", "no-store")
		if r.URL.Path == "/" {
			h.Set("Content-Security-Policy", "default-src 'none'; style-src 'unsafe-inline'; base-uri 'none'; form-action 'none'; frame-ancestors 'none'")
		} else {
			h.Set("Content-Security-Policy", "default-src 'none'; frame-ancestors 'none'")
		}
		next.ServeHTTP(w, r)
	})
}

func hostGuard(next http.Handler, bindHost string) http.Handler {
	normBind := normalizeHost(bindHost)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Vary", "Origin, Sec-Fetch-Site")

		host := normalizeHost(r.Host)
		if host == "" || (!isLoopbackHost(host) && (isWildcardHost(normBind) || host != normBind)) {
			http.Error(w, "forbidden: host not allowed", http.StatusForbidden)
			return
		}
		if sfs := strings.ToLower(strings.TrimSpace(r.Header.Get("Sec-Fetch-Site"))); sfs != "" {
			switch sfs {
			case "same-origin", "same-site", "none":
			default:
				http.Error(w, "forbidden: cross-site request not allowed", http.StatusForbidden)
				return
			}
		}
		if origin := strings.TrimSpace(r.Header.Get("Origin")); origin != "" {
			if !isAllowedOrigin(origin, normBind) {
				http.Error(w, "forbidden: origin not allowed", http.StatusForbidden)
				return
			}
		}
		next.ServeHTTP(w, r)
	})
}

func normalizeHost(h string) string {
	h = strings.TrimSpace(h)
	if parsed, _, err := net.SplitHostPort(h); err == nil {
		h = parsed
	}
	if strings.HasPrefix(h, "[") && strings.HasSuffix(h, "]") {
		h = h[1 : len(h)-1]
	}
	return strings.ToLower(h)
}

func isLoopbackHost(h string) bool {
	h = normalizeHost(h)
	switch h {
	case "127.0.0.1", "localhost", "::1":
		return true
	}
	if ip := net.ParseIP(h); ip != nil {
		return ip.IsLoopback()
	}
	return false
}

func isWildcardHost(h string) bool {
	if h == "" || h == "0.0.0.0" || h == "::" {
		return true
	}
	if ip := net.ParseIP(h); ip != nil {
		return ip.IsUnspecified()
	}
	return false
}

func isAllowedOrigin(origin, normBind string) bool {
	if strings.EqualFold(origin, "null") {
		return false
	}
	u, err := url.Parse(origin)
	if err != nil {
		return false
	}
	scheme := strings.ToLower(u.Scheme)
	if scheme != "http" && scheme != "https" {
		return false
	}
	if u.Host == "" || u.User != nil {
		return false
	}
	host := strings.ToLower(u.Hostname())
	if host == "" || isWildcardHost(host) {
		return false
	}
	if isLoopbackHost(host) {
		return true
	}
	return !isWildcardHost(normBind) && host == normBind
}

func addMetaRefresh(page []byte, interval time.Duration) []byte {
	seconds := int(interval.Round(time.Second) / time.Second)
	if seconds <= 0 {
		seconds = 5
	}
	meta := fmt.Sprintf(`<meta http-equiv="refresh" content="%d">`, seconds)
	return bytes.Replace(page, []byte("</head>"), []byte(meta+"</head>"), 1)
}

func serveQuery(base core.Query, values url.Values) (core.Query, error) {
	q := base
	q.Sources = append([]string(nil), base.Sources...)
	q.SourcePaths = cloneSourcePaths(base.SourcePaths)
	if q.Location == nil {
		q.Location = time.Local
	}

	if v := first(values, "view"); v != "" {
		if !views[v] {
			return q, fmt.Errorf("view must be daily, weekly, monthly, session, summary, blocks, statusline, or trend")
		}
		q.View = v
	}
	if len(values.Get("source")) > maxQueryParamBytes {
		return q, fmt.Errorf("source parameter exceeds maximum length")
	}
	if v := first(values, "source"); v != "" {
		parts := strings.Split(v, ",")
		next := make([]string, 0, len(parts))
		seen := make(map[string]bool, len(parts))
		for _, part := range parts {
			source := strings.TrimSpace(part)
			if source == "" {
				continue
			}
			if !sources[source] {
				return q, fmt.Errorf("source must be claude, codex, opencode, amp, pi, or antigravity")
			}
			if seen[source] {
				continue
			}
			seen[source] = true
			next = append(next, source)
		}
		if len(next) == 0 {
			return q, fmt.Errorf("source must be claude, codex, opencode, amp, pi, or antigravity")
		}
		q.Sources = next
	}
	if len(values.Get("timezone")) > maxQueryParamBytes {
		return q, fmt.Errorf("timezone parameter exceeds maximum length")
	}
	if v := first(values, "timezone"); v != "" {
		loc, err := time.LoadLocation(v)
		if err != nil {
			return q, fmt.Errorf("invalid timezone")
		}
		q.Location = loc
	}
	var err error
	if v := first(values, "since"); v != "" {
		q.Since, err = parseDateBound(v, q.Location, false)
		if err != nil {
			return q, err
		}
	}
	if v := first(values, "until"); v != "" {
		q.Until, err = parseDateBound(v, q.Location, true)
		if err != nil {
			return q, err
		}
	}
	if v := first(values, "by"); v != "" {
		if v != "model" && v != "project" && v != "source" {
			return q, fmt.Errorf("--by must be model, project, or source")
		}
		q.By = v
	}
	if v := first(values, "mode"); v != "" {
		if v != "auto" && v != "calculate" && v != "display" {
			return q, fmt.Errorf("--mode must be auto, calculate, or display")
		}
		q.Mode = v
	}
	if v := first(values, "speed"); v != "" {
		if v != "auto" && v != "standard" && v != "fast" {
			return q, fmt.Errorf("--speed must be auto, standard, or fast")
		}
		if v == "auto" {
			v = core.DetectCodexSpeed()
		}
		q.Speed = v
	}
	if v := first(values, "order"); v != "" {
		if v != "asc" && v != "desc" {
			return q, fmt.Errorf("--order must be asc or desc")
		}
		q.Order = v
	}
	if v := first(values, "start-of-week"); v != "" {
		if v != "monday" && v != "sunday" {
			return q, fmt.Errorf("--start-of-week must be monday or sunday")
		}
		q.StartOfWeek = v
	}
	if len(values.Get("project")) > maxQueryParamBytes {
		return q, fmt.Errorf("project parameter exceeds maximum length")
	}
	if v := first(values, "project"); v != "" {
		q.Project = v
	}
	if len(values.Get("id")) > maxQueryParamBytes {
		return q, fmt.Errorf("id parameter exceeds maximum length")
	}
	if v := first(values, "id"); v != "" {
		q.ID = v
	}
	if v := first(values, "top"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 0 {
			return q, fmt.Errorf("--top must be a non-negative integer")
		}
		q.Top = n
	}
	if v := first(values, "sparkline"); v != "" {
		if v != "cost" && v != "total" && v != "tokens" {
			return q, fmt.Errorf("--sparkline must be cost, total, or tokens")
		}
		q.Sparkline = v
	}
	if err := serveBool(values, "instances", &q.Instances); err != nil {
		return q, err
	}
	if err := serveBool(values, "active", &q.Active); err != nil {
		return q, err
	}
	if err := serveBool(values, "recent", &q.Recent); err != nil {
		return q, err
	}
	// Filesystem-path overrides (path / *-path) are deliberately not honored
	// over HTTP: letting a request repoint the scan roots would turn the server
	// into an arbitrary-directory reader. Requests may filter and slice within
	// the roots chosen at launch, never repoint them. The base query's
	// SourcePaths (set from CLI/config at startup) are the only roots scanned.
	if q.View == "statusline" {
		q.Sources = []string{core.SourceClaude}
		q.View = "blocks"
		q.Active = true
	}
	if q.View == "blocks" {
		q.Sources = []string{core.SourceClaude}
	}
	if q.View == "trend" && q.Sparkline == "" {
		q.Sparkline = "cost"
	}
	return q, nil
}

func first(values url.Values, key string) string {
	return strings.TrimSpace(values.Get(key))
}

func serveBool(values url.Values, key string, dst *bool) error {
	v := first(values, key)
	if v == "" {
		return nil
	}
	parsed, err := strconv.ParseBool(v)
	if err != nil {
		return fmt.Errorf("--%s must be true or false", key)
	}
	*dst = parsed
	return nil
}

func cloneSourcePaths(in map[string][]string) map[string][]string {
	out := make(map[string][]string, len(in))
	for source, paths := range in {
		out[source] = append([]string(nil), paths...)
	}
	return out
}
