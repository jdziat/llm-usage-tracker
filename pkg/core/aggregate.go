package core

import (
	"fmt"
	"sort"
	"strings"
	"time"
)

type rowAcc struct {
	row      Row
	modelIdx map[string]int
}

func newRowAcc(row Row) *rowAcc {
	return &rowAcc{row: row, modelIdx: make(map[string]int)}
}

func (a *rowAcc) addEvent(ev Event) {
	a.row.Add(ev.Tokens)
	model := firstNonEmpty(ev.Model, "unknown")
	if idx, ok := a.modelIdx[model]; ok {
		a.row.ModelBreakdowns[idx].Add(ev.Tokens)
		return
	}
	a.modelIdx[model] = len(a.row.ModelBreakdowns)
	a.row.ModelBreakdowns = append(a.row.ModelBreakdowns, ModelBreakdown{Model: model, Tokens: ev.Tokens})
}

func aggregate(events []Event, cfg Query) []Row {
	if cfg.Location == nil {
		cfg.Location = time.Local
	}
	filtered := filterEvents(events, cfg)
	switch cfg.View {
	case "session":
		return aggregateSessions(filtered, cfg)
	case "summary":
		return aggregateSummary(filtered, cfg, summaryKeyFunc(cfg))
	case "weekly":
		return aggregateByKey(filtered, cfg, func(t time.Time, loc *time.Location) string {
			return weekKey(t, loc, cfg.StartOfWeek)
		})
	case "monthly":
		return aggregateByKey(filtered, cfg, func(t time.Time, _ *time.Location) string {
			return t.In(cfg.Location).Format("2006-01")
		})
	case "blocks":
		return aggregateBlocks(filtered, cfg)
	case "trend":
		return aggregateByKey(filtered, cfg, func(t time.Time, _ *time.Location) string {
			return t.In(cfg.Location).Format("2006-01-02")
		})
	default:
		return aggregateByKey(filtered, cfg, func(t time.Time, _ *time.Location) string {
			return t.In(cfg.Location).Format("2006-01-02")
		})
	}
}

func aggregateSummary(events []Event, cfg Query, keyFn func(Event) string) []Row {
	rows := map[string]*rowAcc{}
	for _, ev := range events {
		displayKey := firstNonEmpty(keyFn(ev), "unknown")
		key := summaryMapKey(displayKey, ev, cfg)
		acc := rows[key]
		if acc == nil {
			acc = newRowAcc(Row{Key: displayKey, Source: sourceForRow(cfg, ev.Source), Start: ev.Time, LastActivity: ev.Time})
			rows[key] = acc
		}
		acc.addEvent(ev)
		if ev.Time.Before(acc.row.Start) {
			acc.row.Start = ev.Time
		}
		if ev.Time.After(acc.row.LastActivity) {
			acc.row.LastActivity = ev.Time
		}
	}
	out := sortedSummaryRows(rows, cfg.Order)
	limit := cfg.Top
	if limit == 0 && cfg.Compare == "" {
		limit = 10
	}
	if limit > 0 && len(out) > limit {
		out = out[:limit]
	}
	return out
}

func summaryKeyFunc(cfg Query) func(Event) string {
	switch cfg.By {
	case "project":
		return func(ev Event) string { return compactProject(ev.Project) }
	case "source":
		return func(ev Event) string { return SourceLabel(ev.Source) }
	default:
		return func(ev Event) string { return firstNonEmpty(ev.Model, "unknown") }
	}
}

func summaryMapKey(displayKey string, ev Event, cfg Query) string {
	if cfg.By == "" || cfg.By == "model" {
		if len(cfg.Sources) != 1 {
			return SourceLabel(ev.Source) + ":" + displayKey
		}
	}
	return displayKey
}

func filterEvents(events []Event, cfg Query) []Event {
	if cfg.Location == nil {
		cfg.Location = time.Local
	}
	projectFilter := strings.ToLower(cfg.Project)
	var out []Event
	for _, ev := range events {
		when := ev.Time
		if when.IsZero() {
			continue
		}
		local := when.In(cfg.Location)
		if !cfg.Since.IsZero() && local.Before(cfg.Since) {
			continue
		}
		if !cfg.Until.IsZero() && local.After(cfg.Until) {
			continue
		}
		if projectFilter != "" && !strings.Contains(strings.ToLower(ev.Project), projectFilter) {
			continue
		}
		if cfg.ID != "" && !strings.Contains(ev.SessionID, cfg.ID) {
			continue
		}
		out = append(out, ev)
	}
	return out
}

func aggregateByKey(events []Event, cfg Query, keyFn func(time.Time, *time.Location) string) []Row {
	if cfg.Location == nil {
		cfg.Location = time.Local
	}
	rows := map[string]*rowAcc{}
	for _, ev := range events {
		key := keyFn(ev.Time, cfg.Location)
		if cfg.Instances {
			key += " " + compactProject(ev.Project)
		}
		if len(cfg.Sources) != 1 {
			key += " " + SourceLabel(ev.Source)
		}
		acc := rows[key]
		if acc == nil {
			acc = newRowAcc(Row{Key: key, Source: sourceForRow(cfg, ev.Source), Start: ev.Time, LastActivity: ev.Time})
			rows[key] = acc
		}
		acc.addEvent(ev)
		if ev.Time.Before(acc.row.Start) {
			acc.row.Start = ev.Time
		}
		if ev.Time.After(acc.row.LastActivity) {
			acc.row.LastActivity = ev.Time
		}
	}
	return sortedRows(rows, cfg.Order)
}

func aggregateSessions(events []Event, cfg Query) []Row {
	rows := map[string]*rowAcc{}
	for _, ev := range events {
		key := ev.SessionID
		if len(cfg.Sources) != 1 {
			key = SourceLabel(ev.Source) + ":" + key
		}
		acc := rows[key]
		if acc == nil {
			acc = newRowAcc(Row{Key: displaySession(ev), Source: sourceForRow(cfg, ev.Source), SessionID: ev.SessionID, Project: ev.Project, Start: ev.Time, LastActivity: ev.Time})
			rows[key] = acc
		}
		acc.addEvent(ev)
		if ev.Time.Before(acc.row.Start) {
			acc.row.Start = ev.Time
		}
		if ev.Time.After(acc.row.LastActivity) {
			acc.row.LastActivity = ev.Time
		}
		if acc.row.Project == "" {
			acc.row.Project = ev.Project
		}
	}
	return sortedRows(rows, cfg.Order)
}

func aggregateBlocks(events []Event, cfg Query) []Row {
	if cfg.Location == nil {
		cfg.Location = time.Local
	}
	if cfg.SessionLength <= 0 {
		cfg.SessionLength = 5 * time.Hour
	}
	rows := map[string]*rowAcc{}
	now := time.Now().In(cfg.Location)
	for _, ev := range events {
		local := ev.Time.In(cfg.Location)
		start := local.Truncate(cfg.SessionLength)
		if cfg.Recent && start.Before(now.Add(-72*time.Hour)) {
			continue
		}
		if cfg.Active && (now.Before(start) || !now.Before(start.Add(cfg.SessionLength))) {
			continue
		}
		key := start.Format(time.RFC3339)
		acc := rows[key]
		if acc == nil {
			acc = newRowAcc(Row{Key: start.Format("2006-01-02 15:04"), Source: sourceForRow(cfg, SourceClaude), Start: start, LastActivity: ev.Time})
			rows[key] = acc
		}
		acc.addEvent(ev)
		if ev.Time.After(acc.row.LastActivity) {
			acc.row.LastActivity = ev.Time
		}
	}
	return sortedRows(rows, cfg.Order)
}

func sortedRows(rows map[string]*rowAcc, order string) []Row {
	out := make([]Row, 0, len(rows))
	for _, acc := range rows {
		sortModelBreakdowns(acc.row.ModelBreakdowns)
		acc.row.ModelsUsed = rankedModelNames(acc.row.ModelBreakdowns)
		out = append(out, acc.row)
	}
	sort.Slice(out, func(i, j int) bool {
		if !out[i].LastActivity.IsZero() || !out[j].LastActivity.IsZero() {
			if order == "asc" {
				return out[i].LastActivity.Before(out[j].LastActivity)
			}
			return out[i].LastActivity.After(out[j].LastActivity)
		}
		if order == "asc" {
			return out[i].Key < out[j].Key
		}
		return out[i].Key > out[j].Key
	})
	return out
}

func sortedSummaryRows(rows map[string]*rowAcc, order string) []Row {
	out := make([]Row, 0, len(rows))
	for _, acc := range rows {
		sortModelBreakdowns(acc.row.ModelBreakdowns)
		acc.row.ModelsUsed = rankedModelNames(acc.row.ModelBreakdowns)
		out = append(out, acc.row)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].CostUSD != out[j].CostUSD {
			if order == "asc" {
				return out[i].CostUSD < out[j].CostUSD
			}
			return out[i].CostUSD > out[j].CostUSD
		}
		if out[i].Total() != out[j].Total() {
			if order == "asc" {
				return out[i].Total() < out[j].Total()
			}
			return out[i].Total() > out[j].Total()
		}
		if order == "asc" {
			return out[i].Key < out[j].Key
		}
		return out[i].Key > out[j].Key
	})
	return out
}

func sortModelBreakdowns(models []ModelBreakdown) {
	sort.Slice(models, func(i, j int) bool {
		if models[i].CostUSD != models[j].CostUSD {
			return models[i].CostUSD > models[j].CostUSD
		}
		if models[i].Total() != models[j].Total() {
			return models[i].Total() > models[j].Total()
		}
		return models[i].Model < models[j].Model
	})
}

func rankedModelNames(models []ModelBreakdown) []string {
	out := make([]string, 0, len(models))
	for _, model := range models {
		if model.Model != "" {
			out = append(out, model.Model)
		}
	}
	return out
}

func weekKey(t time.Time, loc *time.Location, startOfWeek string) string {
	if loc == nil {
		loc = time.Local
	}
	local := t.In(loc)
	if startOfWeek == "sunday" {
		weekday := int(local.Weekday())
		start := time.Date(local.Year(), local.Month(), local.Day(), 0, 0, 0, 0, loc).AddDate(0, 0, -weekday)
		return start.Format("2006-01-02")
	}
	year, week := local.ISOWeek()
	return fmtKey("%04d-W%02d", year, week)
}

func fmtKey(format string, args ...any) string {
	return fmt.Sprintf(format, args...)
}

func sourceForRow(cfg Query, source string) string {
	if len(cfg.Sources) == 1 {
		return SourceLabel(source)
	}
	return ""
}

func displaySession(ev Event) string {
	if ev.Project != "" {
		return compactProject(ev.Project)
	}
	return ev.SessionID
}

func compactProject(project string) string {
	project = strings.TrimRight(project, "/")
	if project == "" {
		return ""
	}
	if i := strings.LastIndex(project, "/"); i >= 0 {
		return project[i+1:]
	}
	return project
}
