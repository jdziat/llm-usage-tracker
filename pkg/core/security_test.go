package core

import (
	"fmt"
	"math"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

func TestDiscoverFilesSkipsSymlinks(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("symlink creation may require elevated privileges on windows")
	}
	outside := t.TempDir()
	secretFile := filepath.Join(outside, "secret.jsonl")
	if err := os.WriteFile(secretFile, []byte(`{"usage":{"input_tokens":99}}`+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	root := t.TempDir()
	regFile := filepath.Join(root, "real.jsonl")
	if err := os.WriteFile(regFile, []byte(`{"usage":{"input_tokens":5}}`+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(secretFile, filepath.Join(root, "link.jsonl")); err != nil {
		t.Fatal(err)
	}

	got, err := discoverFiles([]string{root}, func(p string) bool { return strings.HasSuffix(p, ".jsonl") }, false)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0] != regFile {
		t.Fatalf("discoverFiles = %v, want [%s]", got, regFile)
	}

	agyRoot := t.TempDir()
	regTranscript := filepath.Join(agyRoot, "conv1", ".system_generated", "logs", "transcript.jsonl")
	if err := os.MkdirAll(filepath.Dir(regTranscript), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(regTranscript, []byte("{}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	linkDir := filepath.Join(agyRoot, "conv2", ".system_generated", "logs")
	if err := os.MkdirAll(linkDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(secretFile, filepath.Join(linkDir, "transcript.jsonl")); err != nil {
		t.Fatal(err)
	}

	agyGot, err := discoverAntigravityFiles([]string{agyRoot}, false)
	if err != nil {
		t.Fatal(err)
	}
	if len(agyGot) != 1 || agyGot[0] != regTranscript {
		t.Fatalf("discoverAntigravityFiles = %v, want [%s]", agyGot, regTranscript)
	}
}

func TestOpenRegularFileRejectsSymlinkAndDirectory(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("symlink creation may require elevated privileges on windows")
	}
	dir := t.TempDir()
	target := filepath.Join(dir, "target.txt")
	if err := os.WriteFile(target, []byte("ok"), 0o644); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(dir, "link.txt")
	if err := os.Symlink(target, link); err != nil {
		t.Fatal(err)
	}

	if f, err := openRegularFile(link); err == nil {
		f.Close()
		t.Fatal("openRegularFile followed symlink, want error")
	}
	if f, err := openRegularFile(dir); err == nil {
		f.Close()
		t.Fatal("openRegularFile opened directory, want error")
	}
	f, err := openRegularFile(target)
	if err != nil {
		t.Fatalf("openRegularFile regular file failed: %v", err)
	}
	f.Close()
}

func TestDetectCodexSpeedRejectsSymlinkAndOversizedConfig(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("symlink creation may require elevated privileges on windows")
	}
	outside := t.TempDir()
	fastTarget := filepath.Join(outside, "fast.toml")
	if err := os.WriteFile(fastTarget, []byte(`service_tier = "fast"`+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	codexHome := t.TempDir()
	if err := os.MkdirAll(filepath.Join(codexHome, "sessions"), 0o755); err != nil {
		t.Fatal(err)
	}
	cfgPath := filepath.Join(codexHome, "config.toml")
	if err := os.Symlink(fastTarget, cfgPath); err != nil {
		t.Fatal(err)
	}
	t.Setenv("CODEX_HOME", codexHome)
	if got := DetectCodexSpeed(); got != "standard" {
		t.Fatalf("DetectCodexSpeed followed symlink config = %q, want standard", got)
	}

	if err := os.Remove(cfgPath); err != nil {
		t.Fatal(err)
	}
	f, err := os.Create(cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.WriteString(`service_tier = "fast"` + "\n"); err != nil {
		f.Close()
		t.Fatal(err)
	}
	if err := f.Truncate(maxCodexConfigBytes + 1); err != nil {
		f.Close()
		t.Fatal(err)
	}
	f.Close()

	if got := DetectCodexSpeed(); got != "standard" {
		t.Fatalf("DetectCodexSpeed read oversized config = %q, want standard", got)
	}
}

func TestReadGenericSourceRejectsOversizedJSON(t *testing.T) {
	root := t.TempDir()
	bigPath := filepath.Join(root, "huge.json")
	f, err := os.Create(bigPath)
	if err != nil {
		t.Fatal(err)
	}
	if err := f.Truncate(maxGenericJSONBytes + 1); err != nil {
		f.Close()
		t.Fatal(err)
	}
	f.Close()

	if _, err := readGenericSource(SourceOpenCode, []string{root}, Query{Tolerant: false}, nil); err == nil {
		t.Fatal("strict readGenericSource accepted oversized json, want error")
	}
	events, err := readGenericSource(SourceOpenCode, []string{root}, Query{Tolerant: true}, nil)
	if err != nil {
		t.Fatalf("tolerant readGenericSource returned error: %v", err)
	}
	if len(events) != 0 {
		t.Fatalf("tolerant readGenericSource returned %d events, want 0", len(events))
	}
}

func TestNumericParsingRejectsOverflowNaNInf(t *testing.T) {
	m := map[string]any{
		"overflow_num":   jsonNumber("999999999999999999999999999"),
		"overflow_str":   "999999999999999999999999999",
		"nan_float":      math.NaN(),
		"pos_inf_float":  math.Inf(1),
		"neg_inf_float":  math.Inf(-1),
		"max_int64_flt":  float64(math.MaxInt64),
		"nan_str":        "NaN",
		"inf_str":        "Inf",
		"neg_inf_str":    "-Inf",
		"overflow_float": jsonNumber("1e500"),
	}
	for _, k := range []string{"overflow_num", "overflow_str", "nan_float", "pos_inf_float", "neg_inf_float", "max_int64_flt"} {
		if got := intAt(m, k); got != 0 {
			t.Errorf("intAt(%s) = %d, want 0", k, got)
		}
	}
	for _, k := range []string{"nan_float", "pos_inf_float", "neg_inf_float", "nan_str", "inf_str", "neg_inf_str", "overflow_float"} {
		if got := floatAt(m, k); got != 0 {
			t.Errorf("floatAt(%s) = %v, want 0", k, got)
		}
	}
}

func jsonNumber(s string) any {
	m, err := parseJSONLine([]byte(`{"n":` + s + `}`))
	if err != nil {
		return nil
	}
	return m["n"]
}

func TestSanitizeTokensAndSaturatingArithmetic(t *testing.T) {
	dirty := Tokens{
		Input:         -10,
		Output:        -20,
		CacheCreation: -30,
		CacheRead:     -40,
		Reasoning:     -50,
		CostUSD:       math.NaN(),
		Credits:       math.Inf(-1),
	}
	clean := sanitizeTokens(dirty)
	if clean != (Tokens{}) {
		t.Fatalf("sanitizeTokens = %+v, want zero Tokens", clean)
	}

	var acc Tokens
	acc.Add(Tokens{Input: math.MaxInt64 - 5, Output: math.MaxInt64 - 5, CostUSD: 1.5})
	acc.Add(Tokens{Input: 100, Output: 100, CostUSD: math.NaN()})
	if acc.Input != math.MaxInt64 || acc.Output != math.MaxInt64 {
		t.Fatalf("saturating Add wrapped: %+v", acc)
	}
	if total := acc.Total(); total != math.MaxInt64 {
		t.Fatalf("saturating Total = %d, want MaxInt64", total)
	}
	if acc.CostUSD != 1.5 {
		t.Fatalf("CostUSD after adding NaN = %v, want 1.5", acc.CostUSD)
	}
}

func TestParsersSanitizeNegativeValues(t *testing.T) {
	root := t.TempDir()
	claudeFile := filepath.Join(root, "claude.jsonl")
	claudeLine := `{"requestId":"r1","timestamp":"2026-06-01T10:00:00Z","message":{"role":"assistant","model":"claude-sonnet-4-6","usage":{"input_tokens":-100,"output_tokens":5,"costUSD":-9.5}}}` + "\n"
	if err := os.WriteFile(claudeFile, []byte(claudeLine), 0o644); err != nil {
		t.Fatal(err)
	}
	events, err := readClaude([]string{root}, Query{}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(events) != 1 || events[0].Tokens.Input != 0 || events[0].Tokens.Output != 5 || events[0].Tokens.CostUSD != 0 {
		t.Fatalf("claude sanitized events = %+v", events)
	}

	codexRoot := t.TempDir()
	codexData := strings.Join([]string{
		`{"timestamp":"2026-06-01T10:00:00Z","type":"event_msg","payload":{"type":"token_count","info":{"total_token_usage":{"input_tokens":100,"cached_input_tokens":20,"output_tokens":50}}}}`,
		`{"timestamp":"2026-06-01T10:01:00Z","type":"event_msg","payload":{"type":"token_count","info":{"total_token_usage":{"input_tokens":10,"cached_input_tokens":5,"output_tokens":5}}}}`,
		`{"timestamp":"2026-06-01T10:02:00Z","type":"event_msg","payload":{"type":"token_count","info":{"last_token_usage":{"input_tokens":10,"cached_input_tokens":-50,"output_tokens":-5}}}}`,
	}, "\n") + "\n"
	if err := os.WriteFile(filepath.Join(codexRoot, "rollout-2026-06-01T10-00-00-s1.jsonl"), []byte(codexData), 0o644); err != nil {
		t.Fatal(err)
	}
	codexEvents, err := readCodex([]string{codexRoot}, Query{}, nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, ev := range codexEvents {
		if ev.Tokens.Input < 0 || ev.Tokens.Output < 0 || ev.Tokens.CacheRead < 0 || ev.Tokens.Reasoning < 0 {
			t.Fatalf("codex emitted negative tokens: %+v", ev.Tokens)
		}
	}
	if len(codexEvents) != 2 || codexEvents[1].Tokens.Input != 10 {
		t.Fatalf("codexEvents = %+v, want 2 events with second input=10", codexEvents)
	}

	if cost := calculateCost("claude-sonnet-4-6", Tokens{Input: -1000, Output: -1000}, "standard"); cost != 0 {
		t.Fatalf("calculateCost with negative tokens = %v, want 0", cost)
	}
}

func TestCompareAndSparklineGuardNonFinite(t *testing.T) {
	if got := pctCost(math.NaN(), 10); got != 0 {
		t.Fatalf("pctCost(NaN, 10) = %v, want 0", got)
	}
	if got := pctCost(math.Inf(1), 10); got != 0 {
		t.Fatalf("pctCost(+Inf, 10) = %v, want 0", got)
	}
	if got := pctCost(10, math.Inf(-1)); got != 0 {
		t.Fatalf("pctCost(10, -Inf) = %v, want 0", got)
	}
	row := DiffRow{Current: Tokens{CostUSD: math.Inf(1)}, Baseline: Tokens{CostUSD: 1}}
	if got := row.DeltaCost(); got != 0 {
		t.Fatalf("DeltaCost(+Inf) = %v, want 0", got)
	}

	series := []float64{math.NaN(), math.Inf(1), math.Inf(-1), 2.5, 5.0}
	out := Sparkline(series, true)
	if len(out) != len(series) {
		t.Fatalf("Sparkline len = %d, want %d", len(out), len(series))
	}
	min, max, total := seriesStats(series)
	if math.IsNaN(min) || math.IsNaN(max) || math.IsNaN(total) || math.IsInf(total, 0) {
		t.Fatalf("seriesStats returned non-finite: min=%v max=%v total=%v", min, max, total)
	}
	if idx := levelIndex(math.NaN(), -1e308, 1e308); idx < 0 || idx > 7 {
		t.Fatalf("levelIndex out of bounds: %d", idx)
	}
}

func TestStrictModeFailsClosedOnReadErrors(t *testing.T) {
	root := t.TempDir()
	projectDir := filepath.Join(root, "project")
	if err := os.MkdirAll(projectDir, 0o755); err != nil {
		t.Fatal(err)
	}
	tooLong := "{" + strings.Repeat("x", 16*1024*1024+1) + "\n"
	if err := os.WriteFile(filepath.Join(projectDir, "bad.jsonl"), []byte(tooLong), 0o644); err != nil {
		t.Fatal(err)
	}

	q := Query{
		Sources:     []string{SourceClaude},
		SourcePaths: map[string][]string{SourceClaude: {root}},
		Location:    time.UTC,
		View:        "daily",
		Tolerant:    false,
	}
	if _, err := LoadAndAggregate(q, nil); err == nil {
		t.Fatal("LoadAndAggregate with Tolerant=false succeeded on scanner error, want error")
	}

	q.Tolerant = true
	res, err := LoadAndAggregate(q, nil)
	if err != nil {
		t.Fatalf("LoadAndAggregate with Tolerant=true failed: %v", err)
	}
	if len(res.Rows) != 0 {
		t.Fatalf("expected 0 rows from skipped file, got %d", len(res.Rows))
	}

	if _, err := readCodex([]string{root}, Query{Tolerant: false}, nil); err == nil {
		t.Fatal("readCodex strict succeeded on scanner error, want error")
	}
	if _, err := readGenericSource(SourceOpenCode, []string{root}, Query{Tolerant: false}, nil); err == nil {
		t.Fatal("readGenericSource strict succeeded on jsonl scanner error, want error")
	}

	agyRoot := t.TempDir()
	agyFile := filepath.Join(agyRoot, "conv1", ".system_generated", "logs", "transcript.jsonl")
	if err := os.MkdirAll(filepath.Dir(agyFile), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(agyFile, []byte(tooLong), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := readAntigravity([]string{agyRoot}, Query{Tolerant: false}, nil); err == nil {
		t.Fatal("readAntigravity strict succeeded on scanner error, want error")
	}
	if _, err := readAntigravity([]string{agyRoot}, Query{Tolerant: true}, nil); err != nil {
		t.Fatalf("readAntigravity tolerant failed: %v", err)
	}
}

func TestNilLocationAndNonPositiveSessionLengthDoNotPanic(t *testing.T) {
	when := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)
	events := []Event{{
		Source:    SourceClaude,
		SessionID: "s1",
		Project:   "/work/app",
		Model:     "claude-sonnet-4-6",
		Time:      when,
		Tokens:    Tokens{Input: 10, Output: 20, CostUSD: 0.5},
	}}

	for _, view := range []string{"daily", "weekly", "monthly", "summary", "session", "blocks", "trend"} {
		rows := aggregate(events, Query{
			View:          view,
			Sources:       []string{SourceClaude},
			Location:      nil,
			SessionLength: -1 * time.Hour,
		})
		if len(rows) == 0 {
			t.Fatalf("view %s returned 0 rows with nil Location", view)
		}
	}

	if got := weekKey(when, nil, "monday"); got == "" {
		t.Fatal("weekKey with nil Location returned empty")
	}
	if got := buildTrend(events, Query{Location: nil}, "cost"); got == nil || len(got.Series) != 1 {
		t.Fatalf("buildTrend with nil Location = %+v", got)
	}

	root := t.TempDir()
	res, err := LoadAndAggregate(Query{
		Sources:     []string{SourceClaude},
		SourcePaths: map[string][]string{SourceClaude: {root}},
		Location:    nil,
		View:        "daily",
	}, nil)
	if err != nil {
		t.Fatalf("LoadAndAggregate with nil Location failed: %v", err)
	}
	if res.View != "daily" {
		t.Fatalf("View = %q, want daily", res.View)
	}
}

func TestFindUsageMapDepthLimitAndAllowlist(t *testing.T) {
	untrusted := map[string]any{
		"content": map[string]any{
			"usage": map[string]any{"input_tokens": float64(500)},
		},
		"tool_result": map[string]any{
			"usage": map[string]any{"input_tokens": float64(600)},
		},
		"arguments": map[string]any{
			"usage": map[string]any{"input_tokens": float64(700)},
		},
	}
	if got := findUsageMap(untrusted); got != nil {
		t.Fatalf("findUsageMap descended into untrusted field: %+v", got)
	}

	deep := map[string]any{"usage": map[string]any{"input_tokens": float64(42)}}
	for i := 0; i <= maxUsageDepth; i++ {
		deep = map[string]any{"data": deep}
	}
	if got := findUsageMap(deep); got != nil {
		t.Fatalf("findUsageMap exceeded maxUsageDepth=%d: %+v", maxUsageDepth, got)
	}

	allowed := map[string]any{
		"response": map[string]any{"usage": map[string]any{"input_tokens": float64(20)}},
		"message":  map[string]any{"usage": map[string]any{"input_tokens": float64(10)}},
	}
	for i := 0; i < 20; i++ {
		got := findUsageMap(allowed)
		if intAt(got, "input_tokens") != 10 {
			t.Fatalf("findUsageMap not deterministic: got %+v, want message usage (10)", got)
		}
	}
}

func TestAggregateManyDistinctModelsAndProjectFilter(t *testing.T) {
	when := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)
	const n = 2000
	events := make([]Event, 0, n*2)
	for i := 0; i < n; i++ {
		model := fmt.Sprintf("model-%04d", i)
		events = append(events,
			Event{Source: SourceClaude, SessionID: "s1", Project: "/Work/Alpha", Model: model, Time: when, Tokens: Tokens{Input: 1, CostUSD: 0.01}},
			Event{Source: SourceClaude, SessionID: "s1", Project: "/Work/Alpha", Model: model, Time: when, Tokens: Tokens{Input: 2, CostUSD: 0.02}},
		)
	}
	rows := aggregate(events, Query{View: "daily", Sources: []string{SourceClaude}, Location: time.UTC, Project: "ALPHA"})
	if len(rows) != 1 {
		t.Fatalf("rows = %d, want 1", len(rows))
	}
	if len(rows[0].ModelBreakdowns) != n {
		t.Fatalf("breakdowns = %d, want %d", len(rows[0].ModelBreakdowns), n)
	}
	if rows[0].Input != n*3 {
		t.Fatalf("total input = %d, want %d", rows[0].Input, n*3)
	}
}

func TestDefaultSourcePathsAndExpandListWithoutHome(t *testing.T) {
	cwd := t.TempDir()
	decoy := filepath.Join(cwd, ".claude", "projects")
	if err := os.MkdirAll(decoy, 0o755); err != nil {
		t.Fatal(err)
	}
	t.Chdir(cwd)
	t.Setenv("HOME", "")
	t.Setenv("USERPROFILE", "")
	t.Setenv("CLAUDE_CONFIG_DIR", "")

	if got := DefaultSourcePaths(SourceClaude); len(got) != 0 {
		t.Fatalf("DefaultSourcePaths without HOME = %v, want nil", got)
	}

	expanded := ExpandList("~ , ~/sub , /abs/path", "")
	if len(expanded) != 1 || expanded[0] != "/abs/path" {
		t.Fatalf("ExpandList without HOME = %v, want [/abs/path]", expanded)
	}
}

func TestReadClaudePerFileDedupAndSyntheticBeforeSeen(t *testing.T) {
	root := t.TempDir()
	fileA := filepath.Join(root, "a.jsonl")
	fileB := filepath.Join(root, "b.jsonl")

	dataA := strings.Join([]string{
		`{"requestId":"req_shared","timestamp":"2026-06-01T10:00:00Z","message":{"role":"assistant","model":"<synthetic>","usage":{"input_tokens":0,"output_tokens":0}}}`,
		`{"requestId":"req_shared","timestamp":"2026-06-01T10:00:01Z","message":{"role":"assistant","model":"claude-sonnet-4-6","usage":{"input_tokens":15,"output_tokens":5}}}`,
	}, "\n") + "\n"
	dataB := `{"requestId":"req_shared","timestamp":"2026-06-01T10:05:00Z","message":{"role":"assistant","model":"claude-sonnet-4-6","usage":{"input_tokens":25,"output_tokens":10}}}` + "\n"

	if err := os.WriteFile(fileA, []byte(dataA), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(fileB, []byte(dataB), 0o644); err != nil {
		t.Fatal(err)
	}

	events, err := readClaude([]string{root}, Query{}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(events) != 2 {
		t.Fatalf("events = %d, want 2: %+v", len(events), events)
	}
}

func TestTrendWindowClampedAndMultiCenturyCalendarDayDiff(t *testing.T) {
	a := time.Date(1900, 1, 1, 0, 0, 0, 0, time.UTC)
	b := time.Date(2500, 1, 1, 0, 0, 0, 0, time.UTC)
	diff := calendarDayDiff(a, b)
	if diff != 219146 {
		t.Fatalf("calendarDayDiff(1900-01-01, 2500-01-01) = %d, want 219146", diff)
	}

	events := []Event{
		{Time: a, Tokens: Tokens{CostUSD: 1}},
		{Time: b, Tokens: Tokens{CostUSD: 2}},
	}
	trend := buildTrend(events, Query{Location: time.UTC}, "cost")
	if len(trend.Series) != maxTrendDays {
		t.Fatalf("trend series len = %d, want %d", len(trend.Series), maxTrendDays)
	}
	wantStart := b.AddDate(0, 0, -(maxTrendDays - 1))
	if !trend.Start.Equal(wantStart) {
		t.Fatalf("trend.Start = %v, want %v", trend.Start, wantStart)
	}
	if trend.Series[len(trend.Series)-1] != 2 {
		t.Fatalf("last bucket = %v, want 2", trend.Series[len(trend.Series)-1])
	}
}
