package usage

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/jdziat/llm-usage-tracker/pkg/core"
)

func TestParseArgsAllowsFlagsBeforePositionals(t *testing.T) {
	want := time.Date(2026, 5, 1, 0, 0, 0, 0, time.Local)
	cases := []struct {
		name string
		args []string
	}{
		{"flag after view", []string{"daily", "--since", "2026-05-01"}},
		{"flag before view", []string{"--since", "2026-05-01", "daily"}},
		{"equals form before view", []string{"--since=2026-05-01", "daily"}},
		{"flag between source and view", []string{"claude", "--since", "2026-05-01", "daily"}},
		{"flag first with later flag", []string{"--since", "2026-05-01", "summary", "--top", "5"}},
		{"flag before source and view", []string{"--since", "2026-05-01", "claude", "daily"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			q, _, _, err := parseArgs(tc.args)
			if err != nil {
				t.Fatalf("parseArgs(%v) returned error: %v", tc.args, err)
			}
			if !q.Since.Equal(want) {
				t.Fatalf("parseArgs(%v) Since = %v, want %v", tc.args, q.Since, want)
			}
		})
	}
}

func TestParseArgsRejectsSourceAfterView(t *testing.T) {
	if _, _, _, err := parseArgs([]string{"daily", "claude"}); err == nil {
		t.Fatal("expected error for source after view, got nil")
	}
}

func TestParseArgsRejectsUnknownPositional(t *testing.T) {
	if _, _, _, err := parseArgs([]string{"daily", "bogus"}); err == nil {
		t.Fatal("expected error for unknown positional, got nil")
	}
}

func TestParseArgsRejectsUnknownField(t *testing.T) {
	_, _, _, err := parseArgs([]string{"--fields", "bogus,cost"})
	if err == nil {
		t.Fatal("expected unknown field error, got nil")
	}
	if !strings.Contains(err.Error(), "unknown field") || !strings.Contains(err.Error(), "valid fields") {
		t.Fatalf("error = %q, want valid fields message", err.Error())
	}
}

func TestParseArgsByFlag(t *testing.T) {
	q, _, _, err := parseArgs([]string{"summary", "--by", "project"})
	if err != nil {
		t.Fatal(err)
	}
	if q.By != "project" {
		t.Fatalf("By = %q, want project", q.By)
	}
	if _, _, _, err := parseArgs([]string{"summary", "--by", "bogus"}); err == nil {
		t.Fatal("expected invalid --by error, got nil")
	}
}

func TestConfigPrecedenceAndMissingFile(t *testing.T) {
	dir := t.TempDir()
	configPath := filepath.Join(dir, "config.json")
	if err := os.WriteFile(configPath, []byte(`{
		"source":"claude",
		"view":"summary",
		"format":"pretty",
		"timezone":"UTC",
		"order":"asc",
		"start_of_week":"sunday",
		"mode":"calculate",
		"by":"source",
		"speed":"standard",
		"top":5,
		"session_length":5,
		"fields":"models,cost,total",
		"budget":{"budget":25,"period":"week","token_budget":5000,"exit":true}
	}`), 0o644); err != nil {
		t.Fatal(err)
	}

	q, opts, _, err := parseArgs([]string{"--config", configPath, "--format", "json"})
	if err != nil {
		t.Fatal(err)
	}
	if got := q.Sources; len(got) != 1 || got[0] != "claude" {
		t.Fatalf("sources = %v, want config source claude", got)
	}
	if q.View != "summary" {
		t.Fatalf("view = %q, want config view summary", q.View)
	}
	if opts.Format != "json" {
		t.Fatalf("format = %q, want explicit flag json", opts.Format)
	}
	if q.Order != "asc" || q.StartOfWeek != "sunday" || q.Mode != "calculate" || q.Speed != "standard" || q.Top != 5 {
		t.Fatalf("config defaults not applied: q=%+v", q)
	}
	if q.By != "source" {
		t.Fatalf("by = %q, want source", q.By)
	}
	if q.Location.String() != "UTC" {
		t.Fatalf("timezone = %q, want UTC", q.Location)
	}
	if q.SessionLength != 5*time.Hour {
		t.Fatalf("session length = %v, want 5h", q.SessionLength)
	}
	if got := strings.Join(opts.Fields, ","); got != "models,cost,total" {
		t.Fatalf("fields = %q, want config fields", got)
	}
	if opts.Budget != 25 || opts.BudgetPeriod != "week" || opts.TokenBudget != 5000 || !opts.BudgetExit {
		t.Fatalf("budget config not applied: opts=%+v", opts)
	}

	t.Setenv("LLMUT_CONFIG", "")
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(dir, "missing-xdg"))
	q, opts, _, err = parseArgs(nil)
	if err != nil {
		t.Fatalf("missing default XDG config returned error: %v", err)
	}
	if q.View != "daily" || opts.Format != "table" {
		t.Fatalf("missing default config changed defaults: view=%q format=%q", q.View, opts.Format)
	}

	if _, _, _, err := parseArgs([]string{"--config", filepath.Join(dir, "missing.json")}); err == nil {
		t.Fatal("expected error for missing explicit --config, got nil")
	}
}

func TestCompletion(t *testing.T) {
	for _, shell := range []string{"bash", "zsh", "fish"} {
		t.Run(shell, func(t *testing.T) {
			var out bytes.Buffer
			if err := Run([]string{"completion", shell}, &out, &bytes.Buffer{}); err != nil {
				t.Fatal(err)
			}
			if strings.TrimSpace(out.String()) == "" {
				t.Fatalf("%s completion was empty", shell)
			}
		})
	}
	var out bytes.Buffer
	err := Run([]string{"completion", "powershell"}, &out, &bytes.Buffer{})
	if err == nil {
		t.Fatal("expected invalid shell error, got nil")
	}
	if !strings.Contains(err.Error(), "supported shells") {
		t.Fatalf("error = %q, want supported shells", err.Error())
	}
}

func TestParseArgsAntigravity(t *testing.T) {
	q, _, _, err := parseArgs([]string{"antigravity", "daily", "--antigravity-path", "/tmp/agy-brain"})
	if err != nil {
		t.Fatalf("parseArgs returned error: %v", err)
	}
	if len(q.Sources) != 1 || q.Sources[0] != "antigravity" {
		t.Fatalf("sources = %v, want [antigravity]", q.Sources)
	}
	if got := q.SourcePaths["antigravity"]; len(got) != 1 || got[0] != "/tmp/agy-brain" {
		t.Fatalf("antigravity path = %v, want [/tmp/agy-brain]", got)
	}
}

func TestParseArgsSetsTolerantTrue(t *testing.T) {
	q, opts, _, err := parseArgs([]string{"daily"})
	if err != nil {
		t.Fatalf("parseArgs returned error: %v", err)
	}
	if opts.Debug {
		t.Fatal("expected Debug to default to false")
	}
	if !q.Tolerant {
		t.Fatal("expected Tolerant to be true by default")
	}
}

func TestParseArgsNumericBounds(t *testing.T) {
	invalidCases := []struct {
		name string
		args []string
	}{
		{"refresh non-numeric", []string{"--refresh-interval", "abc"}},
		{"refresh NaN", []string{"--refresh-interval", "NaN"}},
		{"refresh +Inf", []string{"--refresh-interval", "+Inf"}},
		{"refresh too small", []string{"--refresh-interval", "0.4"}},
		{"refresh zero", []string{"--refresh-interval", "0"}},
		{"refresh negative", []string{"--refresh-interval", "-2"}},
		{"refresh too large", []string{"--refresh-interval", "86401"}},
		{"session-length non-numeric", []string{"--session-length", "abc"}},
		{"session-length NaN", []string{"--session-length", "NaN"}},
		{"session-length +Inf", []string{"--session-length", "+Inf"}},
		{"session-length too small", []string{"--session-length", "0.009"}},
		{"session-length zero", []string{"--session-length", "0"}},
		{"session-length negative", []string{"--session-length", "-1"}},
		{"session-length too large", []string{"--session-length", "8761"}},
		{"budget NaN", []string{"--budget", "NaN"}},
		{"budget +Inf", []string{"--budget", "+Inf"}},
		{"budget -Inf", []string{"--budget", "-Inf"}},
		{"budget negative", []string{"--budget", "-0.01"}},
		{"token-budget negative", []string{"--token-budget", "-1"}},
		{"top negative", []string{"--top", "-1"}},
		{"token-limit non-numeric", []string{"--token-limit", "bogus"}},
		{"token-limit zero", []string{"--token-limit", "0"}},
		{"token-limit negative", []string{"--token-limit", "-100"}},
	}
	for _, tc := range invalidCases {
		t.Run(tc.name, func(t *testing.T) {
			if _, _, _, err := parseArgs(tc.args); err == nil {
				t.Fatalf("parseArgs(%v) succeeded, want error", tc.args)
			}
		})
	}

	validCases := []struct {
		name string
		args []string
	}{
		{"refresh min", []string{"--refresh-interval", "0.5"}},
		{"refresh max", []string{"--refresh-interval", "86400"}},
		{"session-length min", []string{"--session-length", "0.01"}},
		{"session-length max", []string{"--session-length", "8760"}},
		{"budget zero", []string{"--budget", "0"}},
		{"budget positive", []string{"--budget", "12.5"}},
		{"token-budget zero", []string{"--token-budget", "0"}},
		{"top zero", []string{"--top", "0"}},
		{"token-limit max", []string{"--token-limit", "max"}},
		{"token-limit positive", []string{"--token-limit", "50000"}},
	}
	for _, tc := range validCases {
		t.Run(tc.name, func(t *testing.T) {
			if _, _, _, err := parseArgs(tc.args); err != nil {
				t.Fatalf("parseArgs(%v) returned error: %v", tc.args, err)
			}
		})
	}
}

func TestParseDateBoundDST(t *testing.T) {
	loc, err := time.LoadLocation("America/New_York")
	if err != nil {
		t.Skipf("timezone America/New_York unavailable: %v", err)
	}
	cases := []struct {
		name string
		date string
		want time.Time
	}{
		{
			name: "spring forward",
			date: "2026-03-08",
			want: time.Date(2026, 3, 8, 23, 59, 59, int(time.Second-time.Nanosecond), loc),
		},
		{
			name: "fall back",
			date: "2026-11-01",
			want: time.Date(2026, 11, 1, 23, 59, 59, int(time.Second-time.Nanosecond), loc),
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := parseDateBound(tc.date, loc, true)
			if err != nil {
				t.Fatalf("parseDateBound(%q) error: %v", tc.date, err)
			}
			if !got.Equal(tc.want) {
				t.Fatalf("parseDateBound(%q) = %v, want %v", tc.date, got, tc.want)
			}
		})
	}
}

func TestOutputWriterPermissionsAndRejectsSymlink(t *testing.T) {
	dir := t.TempDir()
	outPath := filepath.Join(dir, "report.txt")

	w, commit, abort, err := outputWriter(bytes.NewBuffer(nil), outPath)
	if err != nil {
		t.Fatalf("outputWriter error: %v", err)
	}
	defer abort()
	if _, err := w.Write([]byte("usage report\n")); err != nil {
		t.Fatal(err)
	}
	if err := commit(); err != nil {
		t.Fatalf("commit error: %v", err)
	}

	data, err := os.ReadFile(outPath)
	if err != nil {
		t.Fatal(err)
	}
	if string(data) != "usage report\n" {
		t.Fatalf("content = %q, want %q", string(data), "usage report\n")
	}
	if runtime.GOOS != "windows" {
		info, err := os.Stat(outPath)
		if err != nil {
			t.Fatal(err)
		}
		if perm := info.Mode().Perm(); perm != 0o600 {
			t.Fatalf("file mode = %04o, want 0600", perm)
		}
	}

	targetPath := filepath.Join(dir, "target.txt")
	if err := os.WriteFile(targetPath, []byte("original"), 0o600); err != nil {
		t.Fatal(err)
	}
	linkPath := filepath.Join(dir, "link.txt")
	if err := os.Symlink(targetPath, linkPath); err != nil {
		t.Skipf("symlink unavailable: %v", err)
	}
	if _, _, _, err := outputWriter(bytes.NewBuffer(nil), linkPath); err == nil {
		t.Fatal("expected symlink output path to fail, got nil")
	}
	after, err := os.ReadFile(targetPath)
	if err != nil {
		t.Fatal(err)
	}
	if string(after) != "original" {
		t.Fatalf("symlink target was modified: got %q, want %q", string(after), "original")
	}

	abortPath := filepath.Join(dir, "aborted.txt")
	_, _, abortOnly, err := outputWriter(bytes.NewBuffer(nil), abortPath)
	if err != nil {
		t.Fatalf("outputWriter abort test error: %v", err)
	}
	abortOnly()
	if _, err := os.Stat(abortPath); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("aborted output file should not exist, stat err = %v", err)
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range entries {
		if strings.HasPrefix(entry.Name(), ".llmut-") {
			t.Fatalf("leftover temp file found after abort: %s", entry.Name())
		}
	}

	root := writeBudgetFixture(t)
	runOutPath := filepath.Join(dir, "run-report.json")
	if err := Run(budgetArgs(root, "--format", "json", "--output", runOutPath), bytes.NewBuffer(nil), bytes.NewBuffer(nil)); err != nil {
		t.Fatalf("Run --output error: %v", err)
	}
	if runtime.GOOS != "windows" {
		info, err := os.Stat(runOutPath)
		if err != nil {
			t.Fatal(err)
		}
		if perm := info.Mode().Perm(); perm != 0o600 {
			t.Fatalf("Run --output file mode = %04o, want 0600", perm)
		}
	}
	if err := Run(budgetArgs(root, "--format", "json", "--output", linkPath), bytes.NewBuffer(nil), bytes.NewBuffer(nil)); err == nil {
		t.Fatal("expected Run --output symlink to fail, got nil")
	}
	afterRun, err := os.ReadFile(targetPath)
	if err != nil {
		t.Fatal(err)
	}
	if string(afterRun) != "original" {
		t.Fatalf("Run --output modified symlink target: got %q, want %q", string(afterRun), "original")
	}
}

func TestWarningStringAndFormatErrorSanitizeTerminal(t *testing.T) {
	w := core.Warning{
		Source:  "claude\x1b[31m",
		Message: "bad line\x1b]0;pwn\x07\r\ninjected",
	}
	got := warningString(w)
	if strings.ContainsAny(got, "\x1b\x07\r\n") {
		t.Fatalf("warningString leaked control characters: %q", got)
	}
	if got != "claude: bad line injected" {
		t.Fatalf("warningString = %q, want %q", got, "claude: bad line injected")
	}

	errText := FormatError(errors.New("open /tmp/\x1b[2Jfile\x1b]52;c;YQ==\x07\r\nfailed"))
	if strings.ContainsAny(errText, "\x1b\x07\r\n") {
		t.Fatalf("FormatError leaked control characters: %q", errText)
	}
	if errText != "open /tmp/file failed" {
		t.Fatalf("FormatError = %q, want %q", errText, "open /tmp/file failed")
	}
}
