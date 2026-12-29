package core

import (
	"math"
	"time"
)

const (
	SourceClaude      = "claude"
	SourceCodex       = "codex"
	SourceOpenCode    = "opencode"
	SourceAmp         = "amp"
	SourcePI          = "pi"
	SourceAntigravity = "antigravity"
)

var allSources = []string{SourceClaude, SourceCodex, SourceOpenCode, SourceAmp, SourcePI, SourceAntigravity}

func AllSources() []string {
	return append([]string(nil), allSources...)
}

type Tokens struct {
	Input         int64   `json:"inputTokens"`
	Output        int64   `json:"outputTokens"`
	CacheCreation int64   `json:"cacheCreationTokens"`
	CacheRead     int64   `json:"cacheReadTokens"`
	Reasoning     int64   `json:"reasoningTokens,omitempty"`
	CostUSD       float64 `json:"costUSD"`
	Credits       float64 `json:"credits,omitempty"`
}

func (t *Tokens) Add(o Tokens) {
	o = sanitizeTokens(o)
	t.Input = addSat64(t.Input, o.Input)
	t.Output = addSat64(t.Output, o.Output)
	t.CacheCreation = addSat64(t.CacheCreation, o.CacheCreation)
	t.CacheRead = addSat64(t.CacheRead, o.CacheRead)
	t.Reasoning = addSat64(t.Reasoning, o.Reasoning)
	t.CostUSD = addFiniteFloat(t.CostUSD, o.CostUSD)
	t.Credits = addFiniteFloat(t.Credits, o.Credits)
}

func (t Tokens) Total() int64 {
	sum := addSat64(t.Input, t.Output)
	sum = addSat64(sum, t.CacheCreation)
	return addSat64(sum, t.CacheRead)
}

func sanitizeTokens(t Tokens) Tokens {
	if t.Input < 0 {
		t.Input = 0
	}
	if t.Output < 0 {
		t.Output = 0
	}
	if t.CacheCreation < 0 {
		t.CacheCreation = 0
	}
	if t.CacheRead < 0 {
		t.CacheRead = 0
	}
	if t.Reasoning < 0 {
		t.Reasoning = 0
	}
	if math.IsNaN(t.CostUSD) || math.IsInf(t.CostUSD, 0) || t.CostUSD < 0 {
		t.CostUSD = 0
	}
	if math.IsNaN(t.Credits) || math.IsInf(t.Credits, 0) || t.Credits < 0 {
		t.Credits = 0
	}
	return t
}

func addSat64(a, b int64) int64 {
	if b > 0 && a > math.MaxInt64-b {
		return math.MaxInt64
	}
	if b < 0 && a < math.MinInt64-b {
		return math.MinInt64
	}
	return a + b
}

func addFiniteFloat(a, b float64) float64 {
	if math.IsNaN(a) || math.IsInf(a, 0) {
		a = 0
	}
	if math.IsNaN(b) || math.IsInf(b, 0) {
		b = 0
	}
	sum := a + b
	if math.IsNaN(sum) || math.IsInf(sum, 0) {
		return math.MaxFloat64
	}
	return sum
}

type Event struct {
	Source       string    `json:"source"`
	SessionID    string    `json:"sessionId"`
	Project      string    `json:"project,omitempty"`
	Path         string    `json:"path,omitempty"`
	Model        string    `json:"model"`
	Time         time.Time `json:"time"`
	Tokens       Tokens    `json:"tokens"`
	IsFallback   bool      `json:"isFallback,omitempty"`
	RawCostKnown bool      `json:"-"`
}

type ModelBreakdown struct {
	Model string `json:"model"`
	Tokens
}

type Row struct {
	Key             string           `json:"key"`
	Source          string           `json:"source,omitempty"`
	SessionID       string           `json:"sessionId,omitempty"`
	Project         string           `json:"project,omitempty"`
	Start           time.Time        `json:"start,omitempty"`
	LastActivity    time.Time        `json:"lastActivity,omitempty"`
	ModelsUsed      []string         `json:"modelsUsed"`
	ModelBreakdowns []ModelBreakdown `json:"modelBreakdowns,omitempty"`
	Tokens
}
