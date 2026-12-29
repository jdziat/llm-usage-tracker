package core

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
)

func readClaude(roots []string, cfg Query, onProgress Progress) ([]Event, error) {
	files, err := discoverFiles(roots, func(p string) bool { return strings.HasSuffix(p, ".jsonl") }, cfg.Tolerant)
	if err != nil {
		return nil, err
	}
	progress(onProgress, fmt.Sprintf("Scanning Claude: 0/%d files", len(files)))
	var out []Event
	for i, file := range files {
		seen := map[string]bool{}
		events, err := scanJSONL(file, func(m map[string]any) (Event, bool) {
			msg := asMap(m["message"])
			if msg == nil || stringAt(msg, "role") != "assistant" {
				return Event{}, false
			}
			usage := asMap(msg["usage"])
			if usage == nil {
				return Event{}, false
			}
			tok := sanitizeTokens(Tokens{
				Input:         intAt(usage, "input_tokens"),
				Output:        intAt(usage, "output_tokens"),
				CacheCreation: intAt(usage, "cache_creation_input_tokens"),
				CacheRead:     intAt(usage, "cache_read_input_tokens"),
				CostUSD:       floatAt(usage, "costUSD"),
			})
			if stringAt(msg, "model") == "<synthetic>" && tok.Total() == 0 && tok.CostUSD == 0 {
				return Event{}, false
			}
			key := stringAt(m, "requestId")
			if key == "" {
				key = stringAt(msg, "id")
			}
			if key == "" {
				key = stringAt(m, "uuid")
			}
			if key != "" {
				if seen[key] {
					return Event{}, false
				}
				seen[key] = true
			}
			when := parseTimeAny(stringAt(m, "timestamp"))
			return Event{
				Source:       SourceClaude,
				SessionID:    firstNonEmpty(stringAt(m, "sessionId"), basenameSession(file)),
				Project:      firstNonEmpty(stringAt(m, "cwd"), filepath.Base(filepath.Dir(file))),
				Path:         file,
				Model:        firstNonEmpty(stringAt(msg, "model"), "unknown"),
				Time:         when,
				Tokens:       tok,
				RawCostKnown: tok.CostUSD > 0,
			}, true
		})
		if err != nil {
			if cfg.Tolerant {
				continue
			}
			return nil, fmt.Errorf("reading %s: %w", file, err)
		}
		out = append(out, events...)
		progress(onProgress, fmt.Sprintf("Scanning Claude: %d/%d files, %d events", i+1, len(files), len(out)))
	}
	return out, nil
}

func readCodex(roots []string, cfg Query, onProgress Progress) ([]Event, error) {
	files, err := discoverFiles(roots, func(p string) bool { return strings.HasSuffix(p, ".jsonl") }, cfg.Tolerant)
	if err != nil {
		return nil, err
	}
	progress(onProgress, fmt.Sprintf("Scanning Codex: 0/%d files", len(files)))
	var out []Event
	for i, file := range files {
		sessionID := basenameSession(file)
		project := ""
		model := ""
		var prev Tokens
		events, err := scanJSONL(file, func(m map[string]any) (Event, bool) {
			typ := stringAt(m, "type")
			payload := asMap(m["payload"])
			switch typ {
			case "session_meta":
				if id := stringAt(payload, "id"); id != "" {
					sessionID = id
				}
				project = stringAt(payload, "cwd")
				model = stringAt(payload, "model")
				return Event{}, false
			case "turn_context":
				project = firstNonEmpty(stringAt(payload, "cwd"), project)
				model = firstNonEmpty(stringAt(payload, "model"), model)
				return Event{}, false
			case "event_msg":
				if stringAt(payload, "type") != "token_count" {
					return Event{}, false
				}
				info := asMap(payload["info"])
				if info == nil {
					return Event{}, false
				}
				usage := asMap(info["last_token_usage"])
				if usage == nil {
					total := codexTokens(asMap(info["total_token_usage"]))
					delta := sanitizeTokens(Tokens{
						Input:     total.Input - prev.Input,
						Output:    total.Output - prev.Output,
						CacheRead: total.CacheRead - prev.CacheRead,
						Reasoning: total.Reasoning - prev.Reasoning,
					})
					prev = total
					return makeCodexEvent(file, sessionID, project, model, parseTimeAny(stringAt(m, "timestamp")), delta), delta.Total() > 0
				}
				tok := codexTokens(usage)
				return makeCodexEvent(file, sessionID, project, model, parseTimeAny(stringAt(m, "timestamp")), tok), tok.Total() > 0
			default:
				return Event{}, false
			}
		})
		if err != nil {
			if cfg.Tolerant {
				continue
			}
			return nil, fmt.Errorf("reading %s: %w", file, err)
		}
		out = append(out, events...)
		progress(onProgress, fmt.Sprintf("Scanning Codex: %d/%d files, %d events", i+1, len(files), len(out)))
	}
	return out, nil
}

func codexTokens(usage map[string]any) Tokens {
	inputTotal := max64(0, intAt(usage, "input_tokens"))
	cache := max64(0, intAt(usage, "cached_input_tokens"))
	return sanitizeTokens(Tokens{
		Input:     max64(0, inputTotal-cache),
		Output:    intAt(usage, "output_tokens"),
		CacheRead: cache,
		Reasoning: intAt(usage, "reasoning_output_tokens"),
	})
}

func makeCodexEvent(file, sessionID, project, model string, when time.Time, tok Tokens) Event {
	if model == "" {
		model = "gpt-5"
	}
	return Event{
		Source:     SourceCodex,
		SessionID:  firstNonEmpty(sessionID, basenameSession(file)),
		Project:    project,
		Path:       file,
		Model:      model,
		Time:       when,
		Tokens:     tok,
		IsFallback: model == "gpt-5",
	}
}

type antigravityRecord struct {
	Type                string      `json:"type"`
	StepIndex           json.Number `json:"step_index"`
	Model               string      `json:"model"`
	CreatedAt           string      `json:"created_at"`
	Timestamp           string      `json:"timestamp"`
	Cwd                 string      `json:"cwd"`
	Project             string      `json:"project"`
	InputTokens         int64       `json:"input_tokens"`
	OutputTokens        int64       `json:"output_tokens"`
	CacheCreationTokens int64       `json:"cache_creation_tokens"`
	CacheReadTokens     int64       `json:"cache_read_tokens"`
	ReasoningTokens     int64       `json:"reasoning_tokens"`
	ThinkingTokens      int64       `json:"thinking_tokens"`
	Cost                float64     `json:"cost"`
	CostUSD             float64     `json:"costUSD"`
}

func readAntigravity(roots []string, cfg Query, onProgress Progress) ([]Event, error) {
	files, err := discoverAntigravityFiles(roots, cfg.Tolerant)
	if err != nil {
		return nil, err
	}
	progress(onProgress, fmt.Sprintf("Scanning Antigravity: 0/%d files", len(files)))
	var out []Event
	for i, file := range files {
		events, err := scanAntigravityFile(file)
		if err != nil {
			if cfg.Tolerant {
				continue
			}
			return nil, fmt.Errorf("reading %s: %w", file, err)
		}
		out = append(out, events...)
		progress(onProgress, fmt.Sprintf("Scanning Antigravity: %d/%d files, %d events", i+1, len(files), len(out)))
	}
	return out, nil
}

func scanAntigravityFile(file string) ([]Event, error) {
	f, err := openRegularFile(file)
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()
	sessionID := antigravitySessionID(file)
	lastModel := ""
	seenSteps := map[string]bool{}
	var out []Event
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 0, 64*1024), 16*1024*1024)
	for sc.Scan() {
		line := bytes.TrimSpace(sc.Bytes())
		if len(line) == 0 || line[0] != '{' {
			continue
		}
		if !bytes.Contains(line, []byte(`"PLANNER_RESPONSE"`)) && !bytes.Contains(line, []byte(`"CHECKPOINT"`)) {
			continue
		}
		var rec antigravityRecord
		if err := json.Unmarshal(line, &rec); err != nil {
			continue
		}
		if rec.Type != "PLANNER_RESPONSE" && rec.Type != "CHECKPOINT" {
			continue
		}
		stepKey := rec.StepIndex.String()
		dedupKey := ""
		if stepKey != "" {
			dedupKey = rec.Type + ":" + stepKey
			if seenSteps[dedupKey] {
				continue
			}
		}
		model := rec.Model
		if model != "" {
			lastModel = model
		} else {
			model = firstNonEmpty(lastModel, "unknown")
		}
		reasoning := rec.ReasoningTokens
		if reasoning == 0 {
			reasoning = rec.ThinkingTokens
		}
		cost := rec.Cost
		if cost == 0 {
			cost = rec.CostUSD
		}
		tok := sanitizeTokens(Tokens{
			Input:         rec.InputTokens,
			Output:        rec.OutputTokens,
			CacheCreation: rec.CacheCreationTokens,
			CacheRead:     rec.CacheReadTokens,
			Reasoning:     reasoning,
			CostUSD:       cost,
		})
		if tok.Total() == 0 && tok.CostUSD == 0 {
			continue
		}
		if dedupKey != "" {
			seenSteps[dedupKey] = true
		}
		when := parseTimeAny(firstNonEmpty(rec.CreatedAt, rec.Timestamp))
		out = append(out, Event{
			Source:       SourceAntigravity,
			SessionID:    sessionID,
			Project:      firstNonEmpty(rec.Cwd, rec.Project),
			Path:         file,
			Model:        model,
			Time:         when,
			Tokens:       tok,
			RawCostKnown: tok.CostUSD > 0,
		})
	}
	return out, sc.Err()
}

func discoverAntigravityFiles(roots []string, tolerant bool) ([]string, error) {
	var files []string
	for _, root := range roots {
		if root == "" {
			continue
		}
		if st, err := os.Stat(root); err != nil || !st.IsDir() {
			continue
		}
		err := filepath.WalkDir(root, func(path string, d os.DirEntry, err error) error {
			if err != nil {
				if tolerant {
					return nil
				}
				return err
			}
			if d.IsDir() {
				switch d.Name() {
				case ".git", "node_modules", "memory", "steps", "messages", "chunks", "scratch", ".user_uploaded":
					return filepath.SkipDir
				}
				return nil
			}
			if !d.Type().IsRegular() {
				return nil
			}
			if d.Name() == "transcript.jsonl" {
				files = append(files, path)
			}
			return nil
		})
		if err != nil {
			return nil, err
		}
	}
	return files, nil
}

func antigravitySessionID(file string) string {
	logsDir := filepath.Dir(file)
	if filepath.Base(logsDir) == "logs" {
		sysDir := filepath.Dir(logsDir)
		if filepath.Base(sysDir) == ".system_generated" {
			if id := filepath.Base(filepath.Dir(sysDir)); id != "" && id != "." && id != string(filepath.Separator) {
				return id
			}
		} else if id := filepath.Base(sysDir); id != "" && id != "." && id != string(filepath.Separator) {
			return id
		}
	}
	if parent := filepath.Base(logsDir); parent != "" && parent != "." && parent != string(filepath.Separator) && filepath.Base(file) == "transcript.jsonl" {
		return parent
	}
	return basenameSession(file)
}

func readGenericSource(source string, roots []string, cfg Query, onProgress Progress) ([]Event, error) {
	files, err := discoverFiles(roots, func(p string) bool {
		return strings.HasSuffix(p, ".jsonl") || strings.HasSuffix(p, ".json")
	}, cfg.Tolerant)
	if err != nil {
		return nil, err
	}
	progress(onProgress, fmt.Sprintf("Scanning %s: 0/%d files", SourceLabel(source), len(files)))
	var out []Event
	for i, file := range files {
		if strings.HasSuffix(file, ".jsonl") {
			events, err := scanJSONL(file, func(m map[string]any) (Event, bool) {
				return genericEvent(source, file, m)
			})
			if err != nil {
				if cfg.Tolerant {
					continue
				}
				return nil, fmt.Errorf("reading %s: %w", file, err)
			}
			out = append(out, events...)
			progress(onProgress, fmt.Sprintf("Scanning %s: %d/%d files, %d events", SourceLabel(source), i+1, len(files), len(out)))
			continue
		}
		b, err := readRegularFileLimited(file, maxGenericJSONBytes)
		if err != nil {
			if cfg.Tolerant {
				continue
			}
			return nil, fmt.Errorf("reading %s: %w", file, err)
		}
		if !json.Valid(b) {
			continue
		}
		dec := json.NewDecoder(bytes.NewReader(b))
		dec.UseNumber()
		var m map[string]any
		if dec.Decode(&m) == nil {
			if ev, ok := genericEvent(source, file, m); ok {
				out = append(out, ev)
			}
		}
		progress(onProgress, fmt.Sprintf("Scanning %s: %d/%d files, %d events", SourceLabel(source), i+1, len(files), len(out)))
	}
	return out, nil
}

func genericEvent(source, file string, m map[string]any) (Event, bool) {
	usage := findUsageMap(m)
	if usage == nil {
		return Event{}, false
	}
	tok := sanitizeTokens(Tokens{
		Input:         firstInt(usage, "input_tokens", "inputTokens", "prompt_tokens", "promptTokens"),
		Output:        firstInt(usage, "output_tokens", "outputTokens", "completion_tokens", "completionTokens"),
		CacheCreation: firstInt(usage, "cache_creation_input_tokens", "cacheCreationInputTokens", "cache_creation_tokens", "cacheCreationTokens"),
		CacheRead:     firstInt(usage, "cache_read_input_tokens", "cacheReadInputTokens", "cached_input_tokens", "cachedInputTokens"),
		Reasoning:     firstInt(usage, "reasoning_output_tokens", "reasoningTokens"),
		CostUSD:       firstFloat(usage, "cost", "costUSD", "totalCost", "total_cost"),
		Credits:       firstFloat(usage, "credits", "credit"),
	})
	if tok.Total() == 0 && tok.CostUSD == 0 && tok.Credits == 0 {
		return Event{}, false
	}
	when := firstTime(m, usage)
	model := firstNonEmpty(
		stringAt(m, "model"),
		stringAt(m, "modelID"),
		stringAt(m, "modelId"),
		stringAt(usage, "model"),
		stringAt(asMap(m["message"]), "model"),
		"unknown",
	)
	return Event{
		Source:       source,
		SessionID:    firstNonEmpty(stringAt(m, "sessionID"), stringAt(m, "sessionId"), stringAt(m, "id"), basenameSession(file)),
		Project:      firstNonEmpty(stringAt(m, "cwd"), stringAt(m, "project"), filepath.Base(filepath.Dir(file))),
		Path:         file,
		Model:        model,
		Time:         when,
		Tokens:       tok,
		RawCostKnown: tok.CostUSD > 0,
	}, true
}

func scanJSONL(file string, fn func(map[string]any) (Event, bool)) ([]Event, error) {
	f, err := openRegularFile(file)
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()
	var out []Event
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 0, 64*1024), 16*1024*1024)
	for sc.Scan() {
		line := bytes.TrimSpace(sc.Bytes())
		if len(line) == 0 || !bytes.HasPrefix(line, []byte("{")) {
			continue
		}
		m, err := parseJSONLine(line)
		if err != nil {
			continue
		}
		if ev, ok := fn(m); ok {
			out = append(out, ev)
		}
	}
	return out, sc.Err()
}

const maxUsageDepth = 4

var usageContainerKeys = []string{"message", "payload", "info", "metadata", "data", "response", "result"}

func findUsageMap(m map[string]any) map[string]any {
	return findUsageMapDepth(m, 0)
}

func findUsageMapDepth(m map[string]any, depth int) map[string]any {
	if m == nil || depth > maxUsageDepth {
		return nil
	}
	keys := []string{"usage", "tokenUsage", "token_usage", "total_token_usage", "last_token_usage"}
	for _, k := range keys {
		if u := asMap(m[k]); looksLikeUsage(u) {
			return u
		}
	}
	if depth == maxUsageDepth {
		return nil
	}
	for _, k := range usageContainerKeys {
		if cm := asMap(m[k]); cm != nil {
			if u := findUsageMapDepth(cm, depth+1); u != nil {
				return u
			}
		}
	}
	return nil
}

func looksLikeUsage(m map[string]any) bool {
	if m == nil {
		return false
	}
	return firstInt(m, "input_tokens", "inputTokens", "prompt_tokens", "output_tokens", "outputTokens", "completion_tokens") > 0 ||
		firstFloat(m, "cost", "costUSD", "totalCost") > 0
}

func firstTime(ms ...map[string]any) time.Time {
	for _, m := range ms {
		for _, k := range []string{"timestamp", "time", "createdAt", "updatedAt", "lastActivity"} {
			if t := parseTimeAny(stringAt(m, k)); !t.IsZero() {
				return t
			}
		}
	}
	return time.Time{}
}

func firstInt(m map[string]any, keys ...string) int64 {
	for _, k := range keys {
		if n := intAt(m, k); n != 0 {
			return n
		}
	}
	return 0
}

func firstFloat(m map[string]any, keys ...string) float64 {
	for _, k := range keys {
		if n := floatAt(m, k); n != 0 {
			return n
		}
	}
	return 0
}

func firstNonEmpty(values ...string) string {
	for _, v := range values {
		if strings.TrimSpace(v) != "" {
			return v
		}
	}
	return ""
}

func max64(a, b int64) int64 {
	if a > b {
		return a
	}
	return b
}
