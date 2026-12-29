package usage

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"math"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/jdziat/llm-usage-tracker/pkg/core"
)

var views = map[string]bool{"daily": true, "weekly": true, "monthly": true, "session": true, "summary": true, "blocks": true, "statusline": true, "trend": true}
var sources = map[string]bool{core.SourceClaude: true, core.SourceCodex: true, core.SourceOpenCode: true, core.SourceAmp: true, core.SourcePI: true, core.SourceAntigravity: true}

func Run(args []string, stdout, stderr io.Writer) error {
	if len(args) > 0 && args[0] == "completion" {
		return printCompletion(args[1:], stdout)
	}
	q, opts, live, err := parseArgs(args)
	if err != nil {
		if errors.Is(err, flag.ErrHelp) {
			printHelp(stdout)
			return nil
		}
		return err
	}
	if opts.serve {
		return serveHTTP(q, opts, stderr)
	}
	if live {
		if err := validateLiveConfig(opts); err != nil {
			return err
		}
		ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
		defer stop()
		return runLive(q, opts, stdout, stderr, ctx.Done())
	}
	if q.Compare != "" {
		current, baseline, err := baselineQuery(q)
		if err != nil {
			return err
		}
		diff, err := loadCompare(current, baseline, opts, stderr)
		if err != nil {
			return err
		}
		for _, w := range diff.Warnings {
			if opts.Debug {
				fmt.Fprintln(stderr, "warning:", warningString(w))
			}
		}
		out, commitOut, abortOut, err := outputWriter(stdout, opts.OutputPath)
		if err != nil {
			return err
		}
		defer abortOut()
		if opts.Format == "csv" || opts.Format == "html" {
			fmt.Fprintln(stderr, "warning: --compare is not supported for csv/html output; emitting current period only.")
		}
		if err := RenderDiff(out, diff, current, opts); err != nil {
			return err
		}
		return commitOut()
	}
	res, err := load(q, opts, stderr)
	if err != nil {
		return err
	}
	for _, w := range res.Warnings {
		if opts.Debug {
			fmt.Fprintln(stderr, "warning:", warningString(w))
		}
	}
	status, ok, err := evaluateBudget(q, opts)
	if err != nil {
		return err
	}
	if ok && (opts.Format == "table" || opts.Format == "pretty") {
		opts.BudgetStatus = &status
	}
	out, commitOut, abortOut, err := outputWriter(stdout, opts.OutputPath)
	if err != nil {
		return err
	}
	defer abortOut()
	if err := Render(out, res, q, opts); err != nil {
		return err
	}
	if err := commitOut(); err != nil {
		return err
	}
	if ok {
		fmt.Fprintln(stderr, budgetBanner(status))
		if status.BudgetExceeded && opts.BudgetExit {
			return ExitError{Code: 2, Err: fmt.Errorf("budget exceeded")}
		}
	}
	return nil
}

func validateLiveConfig(opts RenderOptions) error {
	if opts.OutputPath != "" || (opts.Format != "table" && opts.Format != "pretty") {
		return fmt.Errorf("--live requires table or pretty output to a terminal")
	}
	return nil
}

func parseArgs(args []string) (core.Query, RenderOptions, bool, error) {
	args = normalizeSparklineArgs(args)
	q := core.Query{
		View:          "daily",
		Sources:       core.AllSources(),
		Location:      time.Local,
		Order:         "desc",
		Mode:          "auto",
		SessionLength: 5 * time.Hour,
		SourcePaths:   map[string][]string{},
		Speed:         "auto",
		StartOfWeek:   "monday",
		By:            "model",
	}
	opts := RenderOptions{
		Format:          "table",
		progress:        true,
		refreshInterval: 5 * time.Second,
		BudgetPeriod:    "month",
		serveHost:       "127.0.0.1",
		servePort:       8787,
	}
	if len(args) > 0 && (args[0] == "help" || args[0] == "--help" || args[0] == "-h") {
		return q, opts, false, flag.ErrHelp
	}
	fs := flag.NewFlagSet("llmut", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	var since, until, timezone, sourcePath, claudePath, codexPath, opencodePath, ampPath, piPath, antigravityPath, tokenLimit, sessionLength, refresh, fields, configPath string
	var ignoredCache bool
	var ignoredLocale string
	var jsonOut bool
	var live bool
	fs.BoolVar(&jsonOut, "json", false, "emit JSON")
	fs.BoolVar(&jsonOut, "j", false, "emit JSON")
	fs.StringVar(&opts.Format, "format", "table", "output format: table, pretty, json, csv, html")
	fs.StringVar(&opts.OutputPath, "output", "", "write report to file")
	fs.StringVar(&opts.OutputPath, "o", "", "write report to file")
	fs.BoolVar(&opts.Breakdown, "breakdown", false, "show per-model breakdown")
	fs.BoolVar(&opts.Breakdown, "b", false, "show per-model breakdown")
	fs.BoolVar(&q.Instances, "instances", false, "group by project")
	fs.BoolVar(&q.Instances, "i", false, "group by project")
	fs.BoolVar(&q.Active, "active", false, "only active block")
	fs.BoolVar(&q.Active, "a", false, "only active block")
	fs.BoolVar(&q.Recent, "recent", false, "recent blocks")
	fs.BoolVar(&q.Recent, "r", false, "recent blocks")
	fs.BoolVar(&opts.Compact, "compact", false, "compact output")
	fs.BoolVar(&opts.Debug, "debug", false, "debug")
	fs.BoolVar(&opts.NoUnicode, "no-unicode", false, "force ASCII sparklines")
	fs.BoolVar(&live, "live", false, "refresh output until interrupted")
	fs.BoolVar(&opts.progress, "progress", true, "show scan progress on stderr")
	fs.BoolFunc("no-progress", "disable scan progress", func(string) error {
		opts.progress = false
		return nil
	})
	fs.BoolVar(&ignoredCache, "cache", false, "no-op, accepted for ccusage statusline compatibility")
	fs.Bool("offline", false, "no-op, accepted for ccusage compatibility (pricing is always offline)")
	fs.Bool("O", false, "no-op, accepted for ccusage compatibility (pricing is always offline)")
	fs.StringVar(&q.View, "view", "daily", "view: daily, weekly, monthly, session, summary, blocks, statusline, trend")
	fs.StringVar(&since, "since", "", "start date")
	fs.StringVar(&until, "until", "", "end date")
	fs.StringVar(&q.Compare, "compare", "", "compare against previous or YYYY-MM-DD..YYYY-MM-DD")
	fs.StringVar(&timezone, "timezone", "", "timezone")
	fs.StringVar(&timezone, "z", "", "timezone")
	fs.StringVar(&q.Order, "order", "desc", "asc or desc")
	fs.StringVar(&q.StartOfWeek, "start-of-week", "monday", "monday or sunday")
	fs.StringVar(&q.Mode, "mode", "auto", "auto, calculate, display")
	fs.StringVar(&q.By, "by", "model", "summary rollup: model, project, or source")
	fs.StringVar(&q.Project, "project", "", "project filter")
	fs.StringVar(&q.Project, "p", "", "project filter")
	fs.StringVar(&q.ID, "id", "", "session id filter")
	fs.IntVar(&q.Top, "top", 0, "limit rows for summary view; defaults to 10")
	fs.StringVar(&sourcePath, "path", "", "source path")
	fs.StringVar(&claudePath, "claude-path", "", "Claude projects path")
	fs.StringVar(&codexPath, "codex-path", "", "Codex home or sessions path")
	fs.StringVar(&opencodePath, "opencode-path", "", "OpenCode data path")
	fs.StringVar(&ampPath, "amp-path", "", "Amp data path")
	fs.StringVar(&piPath, "pi-path", "", "pi-agent sessions path")
	fs.StringVar(&antigravityPath, "antigravity-path", "", "Antigravity brain path")
	fs.StringVar(&tokenLimit, "token-limit", "", "token warning limit")
	fs.StringVar(&sessionLength, "session-length", "5", "block length hours")
	fs.StringVar(&refresh, "refresh-interval", "5", "refresh interval seconds")
	fs.StringVar(&q.Speed, "speed", "auto", "codex pricing speed: auto, standard, fast")
	fs.StringVar(&q.Sparkline, "sparkline", "", "sparkline metric: cost or total")
	fs.StringVar(&fields, "fields", "", "comma-separated columns for table, pretty, and csv output; JSON always emits full rows")
	fs.Float64Var(&opts.Budget, "budget", 0, "cost budget in USD")
	fs.StringVar(&opts.BudgetPeriod, "budget-period", "month", "budget window: day, week, or month")
	fs.Int64Var(&opts.TokenBudget, "token-budget", 0, "token budget")
	fs.BoolVar(&opts.BudgetExit, "budget-exit", false, "exit with code 2 when over budget")
	fs.StringVar(&opts.serveHost, "host", "127.0.0.1", "host for local web dashboard")
	fs.IntVar(&opts.servePort, "port", 8787, "port for local web dashboard")
	fs.StringVar(&ignoredLocale, "locale", "", "no-op, accepted for ccusage compatibility")
	fs.Int("debug-samples", 0, "no-op, accepted for ccusage compatibility")
	fs.StringVar(&configPath, "config", "", "config file path")
	// Allow flags and the positional [source] [view] arguments to appear in any
	// order. Go's flag package stops parsing at the first non-flag token, so
	// loop, collecting the leftover positionals between flag groups. This makes
	// `llmut --since 2026-05-01 daily` behave the same as `llmut daily --since 2026-05-01`.
	var positionals []string
	rest := args
	for {
		if err := fs.Parse(rest); err != nil {
			return q, opts, live, err
		}
		rest = fs.Args()
		if len(rest) == 0 {
			break
		}
		positionals = append(positionals, rest[0])
		rest = rest[1:]
	}
	explicit := explicitFlags(fs)
	configRequired := explicit["config"]
	if configPath == "" {
		if configRequired {
			return q, opts, live, fmt.Errorf("--config path cannot be empty")
		}
		configPath, configRequired = defaultConfigPath()
	}
	if len(positionals) > 0 && sources[positionals[0]] {
		q.Sources = []string{positionals[0]}
		explicit["source"] = true
		positionals = positionals[1:]
	}
	if len(positionals) > 0 && views[positionals[0]] {
		q.View = positionals[0]
		explicit["view"] = true
		positionals = positionals[1:]
	}
	if len(positionals) > 0 && positionals[0] == "serve" {
		opts.serve = true
		positionals = positionals[1:]
	}
	if len(positionals) > 0 && sources[positionals[0]] {
		return q, opts, live, fmt.Errorf("source must appear before view, for example: llmut %s daily", positionals[0])
	}
	if len(positionals) > 0 {
		return q, opts, live, fmt.Errorf("unexpected argument: %s", positionals[0])
	}
	if err := applyConfigDefaults(configPath, configRequired, explicit, &q, &opts, &since, &until, &timezone, &sourcePath, &claudePath, &codexPath, &opencodePath, &ampPath, &piPath, &antigravityPath, &tokenLimit, &sessionLength, &refresh, &fields); err != nil {
		return q, opts, live, err
	}
	if jsonOut {
		opts.Format = "json"
	}
	if fields != "" {
		parsedFields, err := parseFields(fields)
		if err != nil {
			return q, opts, live, err
		}
		opts.Fields = parsedFields
	}
	if opts.Format != "table" && opts.Format != "pretty" && opts.Format != "json" && opts.Format != "csv" && opts.Format != "html" {
		return q, opts, live, fmt.Errorf("--format must be table, pretty, json, csv, or html")
	}
	if !views[q.View] {
		return q, opts, live, fmt.Errorf("view must be daily, weekly, monthly, session, summary, blocks, statusline, or trend")
	}
	for _, source := range q.Sources {
		if !sources[source] {
			return q, opts, live, fmt.Errorf("source must be claude, codex, opencode, amp, pi, or antigravity")
		}
	}
	if timezone != "" {
		loc, err := time.LoadLocation(timezone)
		if err != nil {
			return q, opts, live, err
		}
		q.Location = loc
	}
	var err error
	if q.Since, err = parseDateBound(since, q.Location, false); err != nil {
		return q, opts, live, err
	}
	if q.Until, err = parseDateBound(until, q.Location, true); err != nil {
		return q, opts, live, err
	}
	if q.Compare != "" {
		q.Compare = strings.TrimSpace(q.Compare)
		if q.View == "blocks" || q.View == "statusline" {
			return q, opts, live, fmt.Errorf("--compare is not supported for blocks or statusline views")
		}
		if _, _, err := baselineQuery(q); err != nil {
			return q, opts, live, err
		}
	}
	if q.Order != "asc" && q.Order != "desc" {
		return q, opts, live, fmt.Errorf("--order must be asc or desc")
	}
	if q.StartOfWeek != "monday" && q.StartOfWeek != "sunday" {
		return q, opts, live, fmt.Errorf("--start-of-week must be monday or sunday")
	}
	if q.Mode != "auto" && q.Mode != "calculate" && q.Mode != "display" {
		return q, opts, live, fmt.Errorf("--mode must be auto, calculate, or display")
	}
	if q.By != "model" && q.By != "project" && q.By != "source" {
		return q, opts, live, fmt.Errorf("--by must be model, project, or source")
	}
	if q.Speed != "auto" && q.Speed != "standard" && q.Speed != "fast" {
		return q, opts, live, fmt.Errorf("--speed must be auto, standard, or fast")
	}
	if opts.servePort < 1 || opts.servePort > 65535 {
		return q, opts, live, fmt.Errorf("--port must be between 1 and 65535")
	}
	if q.Sparkline != "" && q.Sparkline != "cost" && q.Sparkline != "total" && q.Sparkline != "tokens" {
		return q, opts, live, fmt.Errorf("--sparkline must be cost, total, or tokens")
	}
	if q.View == "trend" && q.Sparkline == "" {
		q.Sparkline = "cost"
	}
	if !opts.NoUnicode && !localeSupportsUnicode() {
		opts.NoUnicode = true
	}
	if opts.BudgetPeriod != "day" && opts.BudgetPeriod != "week" && opts.BudgetPeriod != "month" {
		return q, opts, live, fmt.Errorf("--budget-period must be day, week, or month")
	}
	if math.IsNaN(opts.Budget) || math.IsInf(opts.Budget, 0) || opts.Budget < 0 {
		return q, opts, live, fmt.Errorf("--budget must be a non-negative finite number")
	}
	if opts.TokenBudget < 0 {
		return q, opts, live, fmt.Errorf("--token-budget must be non-negative")
	}
	if q.Top < 0 {
		return q, opts, live, fmt.Errorf("--top must be non-negative")
	}
	if q.Speed == "auto" {
		q.Speed = core.DetectCodexSpeed()
	}
	if tokenLimit != "" && tokenLimit != "max" {
		limit, err := strconv.ParseInt(tokenLimit, 10, 64)
		if err != nil || limit <= 0 {
			return q, opts, live, fmt.Errorf("--token-limit must be a positive integer or \"max\"")
		}
		opts.TokenLimit = limit
	}
	h, err := strconv.ParseFloat(sessionLength, 64)
	if err != nil || math.IsNaN(h) || math.IsInf(h, 0) || h < 0.01 || h > 8760 {
		return q, opts, live, fmt.Errorf("--session-length must be a number between 0.01 and 8760 hours")
	}
	q.SessionLength = time.Duration(h * float64(time.Hour))
	sec, err := strconv.ParseFloat(refresh, 64)
	if err != nil || math.IsNaN(sec) || math.IsInf(sec, 0) || sec < 0.5 || sec > 86400 {
		return q, opts, live, fmt.Errorf("--refresh-interval must be a number between 0.5 and 86400 seconds")
	}
	opts.refreshInterval = time.Duration(sec * float64(time.Second))
	addPath := func(source, value string) {
		if value != "" {
			q.SourcePaths[source] = core.ExpandList(value, "")
		}
	}
	if sourcePath != "" && len(q.Sources) == 1 {
		addPath(q.Sources[0], sourcePath)
	}
	addPath(core.SourceClaude, claudePath)
	addPath(core.SourceCodex, codexPath)
	addPath(core.SourceOpenCode, opencodePath)
	addPath(core.SourceAmp, ampPath)
	addPath(core.SourcePI, piPath)
	addPath(core.SourceAntigravity, antigravityPath)
	if q.View == "statusline" {
		q.Sources = []string{core.SourceClaude}
		q.View = "blocks"
		q.Active = true
		opts.Compact = true
	}
	if q.View == "blocks" {
		q.Sources = []string{core.SourceClaude}
	}
	q.Tolerant = true
	return q, opts, live, nil
}

func explicitFlags(fs *flag.FlagSet) map[string]bool {
	explicit := map[string]bool{}
	fs.Visit(func(f *flag.Flag) {
		explicit[f.Name] = true
	})
	if explicit["j"] {
		explicit["json"] = true
	}
	if explicit["json"] {
		explicit["format"] = true
	}
	if explicit["o"] {
		explicit["output"] = true
	}
	if explicit["b"] {
		explicit["breakdown"] = true
	}
	if explicit["i"] {
		explicit["instances"] = true
	}
	if explicit["a"] {
		explicit["active"] = true
	}
	if explicit["r"] {
		explicit["recent"] = true
	}
	if explicit["z"] {
		explicit["timezone"] = true
	}
	if explicit["p"] {
		explicit["project"] = true
	}
	if explicit["no-progress"] {
		explicit["progress"] = true
	}
	return explicit
}

func normalizeSparklineArgs(args []string) []string {
	out := make([]string, 0, len(args))
	for i := 0; i < len(args); i++ {
		arg := args[i]
		if arg != "--sparkline" {
			out = append(out, arg)
			continue
		}
		if i+1 >= len(args) || strings.HasPrefix(args[i+1], "-") || views[args[i+1]] || sources[args[i+1]] {
			out = append(out, "--sparkline=cost")
			continue
		}
		out = append(out, arg)
	}
	return out
}

func localeSupportsUnicode() bool {
	locale := os.Getenv("LANG")
	if v := os.Getenv("LC_CTYPE"); v != "" {
		locale = v
	}
	if v := os.Getenv("LC_ALL"); v != "" {
		locale = v
	}
	upper := strings.ToUpper(locale)
	return strings.Contains(upper, "UTF-8") || strings.Contains(upper, "UTF8")
}

func applyConfigDefaults(path string, required bool, explicit map[string]bool, q *core.Query, opts *RenderOptions, since, until, timezone, sourcePath, claudePath, codexPath, opencodePath, ampPath, piPath, antigravityPath, tokenLimit, sessionLength, refresh, fields *string) error {
	cfg, ok, err := loadConfigFile(path, required)
	if err != nil || !ok {
		return err
	}
	if !explicit["source"] {
		switch {
		case len(cfg.Sources) > 0:
			q.Sources = append([]string(nil), cfg.Sources...)
		case cfg.Source != "":
			q.Sources = []string{cfg.Source}
		}
	}
	if cfg.View != "" && !explicit["view"] {
		q.View = cfg.View
	}
	if cfg.Format != "" && !explicit["format"] {
		opts.Format = cfg.Format
	}
	if cfg.Output != "" && !explicit["output"] {
		opts.OutputPath = cfg.Output
	}
	if cfg.Breakdown != nil && !explicit["breakdown"] {
		opts.Breakdown = *cfg.Breakdown
	}
	if cfg.Instances != nil && !explicit["instances"] {
		q.Instances = *cfg.Instances
	}
	if cfg.Active != nil && !explicit["active"] {
		q.Active = *cfg.Active
	}
	if cfg.Recent != nil && !explicit["recent"] {
		q.Recent = *cfg.Recent
	}
	if cfg.Compact != nil && !explicit["compact"] {
		opts.Compact = *cfg.Compact
	}
	if cfg.Debug != nil && !explicit["debug"] {
		opts.Debug = *cfg.Debug
	}
	if cfg.Progress != nil && !explicit["progress"] {
		opts.progress = *cfg.Progress
	}
	if cfg.Since != "" && !explicit["since"] {
		*since = cfg.Since
	}
	if cfg.Until != "" && !explicit["until"] {
		*until = cfg.Until
	}
	if cfg.Timezone != "" && !explicit["timezone"] {
		*timezone = cfg.Timezone
	}
	if cfg.Order != "" && !explicit["order"] {
		q.Order = cfg.Order
	}
	if cfg.StartOfWeek != "" && !explicit["start-of-week"] {
		q.StartOfWeek = cfg.StartOfWeek
	}
	if cfg.Mode != "" && !explicit["mode"] {
		q.Mode = cfg.Mode
	}
	if cfg.By != "" && !explicit["by"] {
		q.By = cfg.By
	}
	if cfg.Project != "" && !explicit["project"] {
		q.Project = cfg.Project
	}
	if cfg.ID != "" && !explicit["id"] {
		q.ID = cfg.ID
	}
	if cfg.Top != nil && !explicit["top"] {
		q.Top = *cfg.Top
	}
	if cfg.Path != "" && !explicit["path"] {
		*sourcePath = cfg.Path
	}
	if cfg.ClaudePath != "" && !explicit["claude-path"] {
		*claudePath = cfg.ClaudePath
	}
	if cfg.CodexPath != "" && !explicit["codex-path"] {
		*codexPath = cfg.CodexPath
	}
	if cfg.OpenCodePath != "" && !explicit["opencode-path"] {
		*opencodePath = cfg.OpenCodePath
	}
	if cfg.AmpPath != "" && !explicit["amp-path"] {
		*ampPath = cfg.AmpPath
	}
	if cfg.PIPath != "" && !explicit["pi-path"] {
		*piPath = cfg.PIPath
	}
	if cfg.AntigravityPath != "" && !explicit["antigravity-path"] {
		*antigravityPath = cfg.AntigravityPath
	}
	if cfg.TokenLimit != "" && !explicit["token-limit"] {
		*tokenLimit = string(cfg.TokenLimit)
	}
	if cfg.SessionLength != "" && !explicit["session-length"] {
		*sessionLength = string(cfg.SessionLength)
	}
	if cfg.RefreshInterval != "" && !explicit["refresh-interval"] {
		*refresh = string(cfg.RefreshInterval)
	}
	if cfg.Speed != "" && !explicit["speed"] {
		q.Speed = cfg.Speed
	}
	if cfg.Fields != "" && !explicit["fields"] {
		*fields = cfg.Fields
	}
	if cfg.Budget.Budget != nil && !explicit["budget"] {
		opts.Budget = *cfg.Budget.Budget
	}
	if cfg.Budget.Period != "" && !explicit["budget-period"] {
		opts.BudgetPeriod = cfg.Budget.Period
	}
	if cfg.Budget.TokenBudget != nil && !explicit["token-budget"] {
		opts.TokenBudget = *cfg.Budget.TokenBudget
	}
	if cfg.Budget.Exit != nil && !explicit["budget-exit"] {
		opts.BudgetExit = *cfg.Budget.Exit
	}
	for source, value := range cfg.Paths {
		switch source {
		case core.SourceClaude:
			if !explicit["claude-path"] {
				*claudePath = value
			}
		case core.SourceCodex:
			if !explicit["codex-path"] {
				*codexPath = value
			}
		case core.SourceOpenCode:
			if !explicit["opencode-path"] {
				*opencodePath = value
			}
		case core.SourceAmp:
			if !explicit["amp-path"] {
				*ampPath = value
			}
		case core.SourcePI:
			if !explicit["pi-path"] {
				*piPath = value
			}
		case core.SourceAntigravity:
			if !explicit["antigravity-path"] {
				*antigravityPath = value
			}
		}
	}
	return nil
}

func parseDateBound(s string, loc *time.Location, end bool) (time.Time, error) {
	if s == "" {
		return time.Time{}, nil
	}
	s = strings.TrimSpace(s)
	layout := "2006-01-02"
	if len(s) == 8 && !strings.Contains(s, "-") {
		layout = "20060102"
	}
	t, err := time.ParseInLocation(layout, s, loc)
	if err != nil {
		return time.Time{}, err
	}
	if end {
		t = t.AddDate(0, 0, 1).Add(-time.Nanosecond)
	}
	return t, nil
}

func baselineQuery(q core.Query) (core.Query, core.Query, error) {
	if q.Location == nil {
		q.Location = time.Local
	}
	switch q.Compare {
	case "previous":
		return previousBaselineQuery(q)
	default:
		parts := strings.Split(q.Compare, "..")
		if len(parts) != 2 || strings.TrimSpace(parts[0]) == "" || strings.TrimSpace(parts[1]) == "" {
			return core.Query{}, core.Query{}, compareSpecError()
		}
		since, err := parseDateBound(parts[0], q.Location, false)
		if err != nil {
			return core.Query{}, core.Query{}, compareSpecError()
		}
		until, err := parseDateBound(parts[1], q.Location, true)
		if err != nil {
			return core.Query{}, core.Query{}, compareSpecError()
		}
		baseline := q
		baseline.Since = since
		baseline.Until = until
		return q, baseline, nil
	}
}

func previousBaselineQuery(q core.Query) (core.Query, core.Query, error) {
	if !q.Since.IsZero() || !q.Until.IsZero() {
		if q.Since.IsZero() || q.Until.IsZero() {
			return core.Query{}, core.Query{}, fmt.Errorf("--compare previous requires both --since and --until, or neither")
		}
		days := calendarDaysInclusive(q.Since, q.Until, q.Location)
		baseline := q
		baseline.Until = q.Since.Add(-time.Nanosecond)
		baseline.Since = q.Since.AddDate(0, 0, -days)
		return q, baseline, nil
	}

	now := time.Now().In(q.Location)
	var currentSince, currentUntil time.Time
	// Default previous windows follow the selected view: monthly compares this
	// calendar month with the previous calendar month, weekly compares this
	// calendar week with the previous week honoring StartOfWeek, and daily plus
	// other views compare today with yesterday. These defaults also set the
	// current query window so both sides are bounded consistently.
	switch q.View {
	case "monthly":
		currentSince = time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, q.Location)
		currentUntil = currentSince.AddDate(0, 1, 0).Add(-time.Nanosecond)
	case "weekly":
		currentSince = weekStart(now, q.Location, q.StartOfWeek)
		currentUntil = currentSince.AddDate(0, 0, 7).Add(-time.Nanosecond)
	default:
		currentSince = time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, q.Location)
		currentUntil = currentSince.AddDate(0, 0, 1).Add(-time.Nanosecond)
	}
	q.Since = currentSince
	q.Until = currentUntil
	baseline := q
	switch q.View {
	case "monthly":
		baseline.Since = currentSince.AddDate(0, -1, 0)
		baseline.Until = currentSince.Add(-time.Nanosecond)
	case "weekly":
		baseline.Since = currentSince.AddDate(0, 0, -7)
		baseline.Until = currentSince.Add(-time.Nanosecond)
	default:
		baseline.Since = currentSince.AddDate(0, 0, -1)
		baseline.Until = currentSince.Add(-time.Nanosecond)
	}
	return q, baseline, nil
}

func calendarDaysInclusive(since, until time.Time, loc *time.Location) int {
	if loc == nil {
		loc = time.Local
	}
	start := since.In(loc)
	end := until.In(loc)
	day := time.Date(start.Year(), start.Month(), start.Day(), 0, 0, 0, 0, loc)
	last := time.Date(end.Year(), end.Month(), end.Day(), 0, 0, 0, 0, loc)
	days := 0
	for !day.After(last) {
		days++
		day = day.AddDate(0, 0, 1)
	}
	return days
}

func weekStart(t time.Time, loc *time.Location, startOfWeek string) time.Time {
	local := t.In(loc)
	start := time.Date(local.Year(), local.Month(), local.Day(), 0, 0, 0, 0, loc)
	weekday := int(start.Weekday())
	if startOfWeek == "sunday" {
		return start.AddDate(0, 0, -weekday)
	}
	if weekday == 0 {
		weekday = 7
	}
	return start.AddDate(0, 0, -(weekday - 1))
}

func compareSpecError() error {
	return fmt.Errorf("--compare must be previous or a date range like 2026-05-01..2026-05-31")
}

func printHelp(w io.Writer) {
	fmt.Fprintln(w, `llmut tracks local coding-agent LLM usage.

Usage:
  llmut [source] [view] [options]
  llmut [source] serve [options]
  llmut completion bash|zsh|fish

Sources:
  claude, codex, opencode, amp, pi, antigravity

Views:
  daily, weekly, monthly, session, summary, blocks, statusline, trend

Examples:
  llmut daily --since 2026-05-01 --breakdown
  llmut summary --since 2026-05-01 --top 10
  llmut codex monthly --json --speed fast
  llmut daily --format html --output usage.html
  llmut daily --format csv --output usage.csv
  llmut trend --since 2026-06-01 --sparkline cost
  llmut daily --no-progress
  llmut claude blocks --active
  llmut claude blocks --active --live
  llmut daily --live --refresh-interval 2
  llmut claude serve --port 8787
  llmut pi session --pi-path ~/.pi/agent/sessions
  llmut antigravity daily --antigravity-path ~/.gemini/antigravity-cli/brain

Options:
  --host <host> binds the web dashboard host (default 127.0.0.1).
  --port <port> binds the web dashboard port (default 8787).
  --view <view> selects the dashboard/report view.
  --fields <list> selects ordered table/pretty/csv columns. Valid fields:
    key, input, output, cache_cr, cache_rd, reasoning, total, cost, credits, models,
    source, session_id, project, start, last
    JSON output always emits the full structured row.
  --compare previous|YYYY-MM-DD..YYYY-MM-DD compares against a baseline period.
  --config <path> reads JSON defaults. If absent, llmut checks $LLMUT_CONFIG,
    then $XDG_CONFIG_HOME/llmut/config.json, then ~/.config/llmut/config.json.

Completions:
  llmut completion bash
  llmut completion zsh
  llmut completion fish`)
}

func printCompletion(args []string, w io.Writer) error {
	if len(args) != 1 {
		return fmt.Errorf("completion shell required; supported shells: bash, zsh, fish")
	}
	switch args[0] {
	case "bash":
		fmt.Fprint(w, bashCompletion())
	case "zsh":
		fmt.Fprint(w, zshCompletion())
	case "fish":
		fmt.Fprint(w, fishCompletion())
	default:
		return fmt.Errorf("unsupported completion shell %q; supported shells: bash, zsh, fish", args[0])
	}
	return nil
}

func bashCompletion() string {
	return `# bash completion for llmut
_llmut() {
  local cur prev
  COMPREPLY=()
  cur="${COMP_WORDS[COMP_CWORD]}"
  prev="${COMP_WORDS[COMP_CWORD-1]}"
  case "$prev" in
    --format) COMPREPLY=( $(compgen -W "table pretty json csv html" -- "$cur") ); return 0 ;;
    --view) COMPREPLY=( $(compgen -W "daily weekly monthly session summary blocks statusline trend" -- "$cur") ); return 0 ;;
    --sparkline) COMPREPLY=( $(compgen -W "cost total" -- "$cur") ); return 0 ;;
    --order) COMPREPLY=( $(compgen -W "asc desc" -- "$cur") ); return 0 ;;
    --start-of-week) COMPREPLY=( $(compgen -W "monday sunday" -- "$cur") ); return 0 ;;
    --mode) COMPREPLY=( $(compgen -W "auto calculate display" -- "$cur") ); return 0 ;;
    --speed) COMPREPLY=( $(compgen -W "auto standard fast" -- "$cur") ); return 0 ;;
    --by) COMPREPLY=( $(compgen -W "model project source" -- "$cur") ); return 0 ;;
    --budget-period) COMPREPLY=( $(compgen -W "day week month" -- "$cur") ); return 0 ;;
  esac
  if [[ "$cur" == -* ]]; then
    COMPREPLY=( $(compgen -W "--json -j --format --output -o --breakdown -b --instances -i --active -a --recent -r --compact --debug --no-unicode --live --progress --no-progress --cache --offline -O --view --since --until --compare --timezone -z --order --start-of-week --mode --by --project -p --id --top --path --claude-path --codex-path --opencode-path --amp-path --pi-path --antigravity-path --token-limit --session-length --refresh-interval --speed --sparkline --fields --budget --budget-period --token-budget --budget-exit --host --port --config --locale --debug-samples --help -h" -- "$cur") )
    return 0
  fi
  COMPREPLY=( $(compgen -W "completion serve claude codex opencode amp pi antigravity daily weekly monthly session summary blocks statusline trend" -- "$cur") )
}
complete -F _llmut llmut
`
}

func zshCompletion() string {
	return `#compdef llmut
_llmut() {
  local -a sources views flags
  sources=(claude codex opencode amp pi antigravity)
  views=(daily weekly monthly session summary blocks statusline trend)
  flags=(
    '--json[emit JSON]' '-j[emit JSON]' '--format[output format]:format:(table pretty json csv html)'
    '--output[write report to file]:file:_files' '-o[write report to file]:file:_files'
    '--breakdown[show per-model breakdown]' '-b[show per-model breakdown]'
    '--instances[group by project]' '-i[group by project]' '--active[only active block]' '-a[only active block]'
    '--recent[recent blocks]' '-r[recent blocks]' '--compact[compact output]' '--debug[debug]' '--no-unicode[force ASCII sparklines]' '--live[live refresh]'
    '--progress[show progress]' '--no-progress[disable progress]' '--cache[compatibility no-op]' '--offline[compatibility no-op]' '-O[compatibility no-op]'
    '--view[view]:view:(daily weekly monthly session summary blocks statusline trend)' '--since[start date]:date:' '--until[end date]:date:' '--compare[comparison baseline]:compare:' '--timezone[timezone]:timezone:' '-z[timezone]:timezone:'
    '--order[sort order]:order:(asc desc)' '--start-of-week[start of week]:(monday sunday)'
    '--mode[cost mode]:mode:(auto calculate display)' '--by[summary rollup]:by:(model project source)' '--project[project filter]:project:' '-p[project filter]:project:'
    '--id[session id filter]:id:' '--top[row limit]:count:' '--path[source path]:path:_files'
    '--claude-path[Claude projects path]:path:_files' '--codex-path[Codex path]:path:_files'
    '--opencode-path[OpenCode path]:path:_files' '--amp-path[Amp path]:path:_files' '--pi-path[pi-agent path]:path:_files' '--antigravity-path[Antigravity brain path]:path:_files'
    '--token-limit[token warning limit]:tokens:' '--session-length[block length hours]:hours:'
    '--refresh-interval[refresh seconds]:seconds:' '--speed[codex speed]:speed:(auto standard fast)' '--sparkline[sparkline metric]:metric:(cost total)'
    '--fields[column list]:fields:' '--budget[cost budget]:usd:' '--budget-period[budget period]:period:(day week month)' '--token-budget[token budget]:tokens:' '--budget-exit[exit when over budget]' '--host[dashboard host]:host:' '--port[dashboard port]:port:' '--config[config file]:file:_files' '--locale[compatibility no-op]:locale:'
    '--debug-samples[compatibility no-op]:count:' '--help[help]' '-h[help]'
  )
  _arguments -C \
    '1:source, view, or subcommand:((completion\:completion serve\:serve claude\:Claude codex\:Codex opencode\:OpenCode amp\:Amp pi\:pi antigravity\:Antigravity daily\:daily weekly\:weekly monthly\:monthly session\:session summary\:summary blocks\:blocks statusline\:statusline trend\:trend))' \
    '2:source, view, or shell:((bash\:bash zsh\:zsh fish\:fish daily\:daily weekly\:weekly monthly\:monthly session\:session summary\:summary blocks\:blocks statusline\:statusline trend\:trend))' \
    $flags
}
_llmut "$@"
`
}

func fishCompletion() string {
	return `# fish completion for llmut
complete -c llmut -f
complete -c llmut -n '__fish_use_subcommand' -a 'completion serve claude codex opencode amp pi antigravity daily weekly monthly session summary blocks statusline trend'
complete -c llmut -n '__fish_seen_subcommand_from completion' -a 'bash zsh fish'
complete -c llmut -l json -s j -d 'emit JSON'
complete -c llmut -l format -a 'table pretty json csv html' -d 'output format'
complete -c llmut -l output -s o -r -d 'write report to file'
complete -c llmut -l breakdown -s b -d 'show per-model breakdown'
complete -c llmut -l instances -s i -d 'group by project'
complete -c llmut -l active -s a -d 'only active block'
complete -c llmut -l recent -s r -d 'recent blocks'
complete -c llmut -l compact -d 'compact output'
complete -c llmut -l debug -d 'debug'
complete -c llmut -l no-unicode -d 'force ASCII sparklines'
complete -c llmut -l live -d 'refresh output'
complete -c llmut -l progress -d 'show progress'
complete -c llmut -l no-progress -d 'disable progress'
complete -c llmut -l view -a 'daily weekly monthly session summary blocks statusline trend' -d 'view'
complete -c llmut -l since -r -d 'start date'
complete -c llmut -l until -r -d 'end date'
complete -c llmut -l compare -r -d 'comparison baseline'
complete -c llmut -l timezone -s z -r -d 'timezone'
complete -c llmut -l order -a 'asc desc' -d 'sort order'
complete -c llmut -l start-of-week -a 'monday sunday' -d 'start of week'
complete -c llmut -l mode -a 'auto calculate display' -d 'cost mode'
complete -c llmut -l by -a 'model project source' -d 'summary rollup'
complete -c llmut -l project -s p -r -d 'project filter'
complete -c llmut -l id -r -d 'session id filter'
complete -c llmut -l top -r -d 'limit rows'
complete -c llmut -l path -r -d 'source path'
complete -c llmut -l claude-path -r -d 'Claude projects path'
complete -c llmut -l codex-path -r -d 'Codex path'
complete -c llmut -l opencode-path -r -d 'OpenCode path'
complete -c llmut -l amp-path -r -d 'Amp path'
complete -c llmut -l pi-path -r -d 'pi-agent path'
complete -c llmut -l antigravity-path -r -d 'Antigravity brain path'
complete -c llmut -l token-limit -r -d 'token warning limit'
complete -c llmut -l session-length -r -d 'block length hours'
complete -c llmut -l refresh-interval -r -d 'refresh seconds'
complete -c llmut -l speed -a 'auto standard fast' -d 'codex pricing speed'
complete -c llmut -l sparkline -a 'cost total' -d 'sparkline metric'
complete -c llmut -l fields -r -d 'column list'
complete -c llmut -l budget -r -d 'cost budget'
complete -c llmut -l budget-period -a 'day week month' -d 'budget period'
complete -c llmut -l token-budget -r -d 'token budget'
complete -c llmut -l budget-exit -d 'exit when over budget'
complete -c llmut -l host -r -d 'dashboard host'
complete -c llmut -l port -r -d 'dashboard port'
complete -c llmut -l config -r -d 'config file'
complete -c llmut -l cache -d 'compatibility no-op'
complete -c llmut -l offline -d 'compatibility no-op'
complete -c llmut -s O -d 'compatibility no-op'
complete -c llmut -l locale -r -d 'compatibility no-op'
complete -c llmut -l debug-samples -r -d 'compatibility no-op'
complete -c llmut -l help -s h -d 'help'
`
}

func outputWriter(stdout io.Writer, path string) (io.Writer, func() error, func(), error) {
	if path == "" || path == "-" {
		return stdout, func() error { return nil }, func() {}, nil
	}
	if info, err := os.Lstat(path); err == nil {
		if info.Mode()&os.ModeSymlink != 0 {
			return nil, nil, nil, fmt.Errorf("refusing to write output through symlink: %s", path)
		}
		if info.IsDir() {
			return nil, nil, nil, fmt.Errorf("output path is a directory: %s", path)
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return nil, nil, nil, err
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), ".llmut-*.tmp")
	if err != nil {
		return nil, nil, nil, err
	}
	tmpPath := tmp.Name()
	if err := tmp.Chmod(0o600); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmpPath)
		return nil, nil, nil, err
	}
	var done bool
	abort := func() {
		if done {
			return
		}
		done = true
		_ = tmp.Close()
		_ = os.Remove(tmpPath)
	}
	commit := func() error {
		if done {
			return nil
		}
		done = true
		if err := tmp.Chmod(0o600); err != nil {
			_ = tmp.Close()
			_ = os.Remove(tmpPath)
			return err
		}
		if err := tmp.Close(); err != nil {
			_ = os.Remove(tmpPath)
			return err
		}
		if info, err := os.Lstat(path); err == nil {
			if info.Mode()&os.ModeSymlink != 0 {
				_ = os.Remove(tmpPath)
				return fmt.Errorf("refusing to write output through symlink: %s", path)
			}
		} else if !errors.Is(err, os.ErrNotExist) {
			_ = os.Remove(tmpPath)
			return err
		}
		if err := os.Rename(tmpPath, path); err != nil {
			_ = os.Remove(tmpPath)
			return err
		}
		return nil
	}
	return tmp, commit, abort, nil
}

func writerIsTerminal(w io.Writer) bool {
	f, ok := w.(*os.File)
	if !ok {
		return false
	}
	st, err := f.Stat()
	if err != nil {
		return false
	}
	return st.Mode()&os.ModeCharDevice != 0
}

func title(q core.Query) string {
	scope := "All Sources"
	if len(q.Sources) == 1 {
		scope = core.SourceLabel(q.Sources[0])
	}
	view := q.View
	if view != "" {
		view = strings.ToUpper(view[:1]) + view[1:]
	}
	if q.View == "trend" {
		metric := q.Sparkline
		if metric == "" {
			metric = "cost"
		}
		view = fmt.Sprintf("%s (%s)", view, metric)
	}
	return fmt.Sprintf("Coding Agent Usage Report - %s - %s", view, scope)
}

func titleDiff(q core.Query) string {
	scope := "All Sources"
	if len(q.Sources) == 1 {
		scope = core.SourceLabel(q.Sources[0])
	}
	view := q.View
	if view != "" {
		view = strings.ToUpper(view[:1]) + view[1:]
	}
	suffix := "(vs baseline)"
	if q.Compare == "previous" {
		suffix = "(vs previous)"
	}
	return fmt.Sprintf("Coding Agent Usage Report - %s %s - %s", view, suffix, scope)
}

func load(q core.Query, opts RenderOptions, stderr io.Writer) (core.Result, error) {
	var indicator *progressIndicator
	var onProgress core.Progress
	if opts.progress && writerIsTerminal(stderr) {
		indicator = newProgressIndicator(stderr)
		indicator.Start()
		defer indicator.Close()
		onProgress = func(stage string) {
			if strings.HasPrefix(stage, "Scanned ") || strings.HasPrefix(stage, "Calculated ") {
				indicator.Done(stage)
				return
			}
			indicator.Set(stage)
		}
	}
	return core.LoadAndAggregate(q, onProgress)
}

func loadCompare(q, baseline core.Query, opts RenderOptions, stderr io.Writer) (core.DiffResult, error) {
	var indicator *progressIndicator
	var onProgress core.Progress
	if opts.progress && writerIsTerminal(stderr) {
		indicator = newProgressIndicator(stderr)
		indicator.Start()
		defer indicator.Close()
		onProgress = func(stage string) {
			if strings.HasPrefix(stage, "Scanned ") || strings.HasPrefix(stage, "Calculated ") {
				indicator.Done(stage)
				return
			}
			indicator.Set(stage)
		}
	}
	return core.LoadAndCompare(q, baseline, onProgress)
}

func warningString(w core.Warning) string {
	msg := sanitizeTerminal(w.Message)
	if w.Source == "" {
		return msg
	}
	return sanitizeTerminal(w.Source) + ": " + msg
}

func FormatError(err error) string {
	if err == nil {
		return ""
	}
	return sanitizeTerminal(err.Error())
}
