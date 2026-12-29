package usage

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
)

const maxConfigBytes = 1 << 20

type fileConfig struct {
	Source          string            `json:"source"`
	Sources         []string          `json:"sources"`
	View            string            `json:"view"`
	Format          string            `json:"format"`
	Output          string            `json:"output"`
	Breakdown       *bool             `json:"breakdown"`
	Instances       *bool             `json:"instances"`
	Active          *bool             `json:"active"`
	Recent          *bool             `json:"recent"`
	Compact         *bool             `json:"compact"`
	Debug           *bool             `json:"debug"`
	Progress        *bool             `json:"progress"`
	Since           string            `json:"since"`
	Until           string            `json:"until"`
	Timezone        string            `json:"timezone"`
	Order           string            `json:"order"`
	StartOfWeek     string            `json:"start_of_week"`
	Mode            string            `json:"mode"`
	By              string            `json:"by"`
	Project         string            `json:"project"`
	ID              string            `json:"id"`
	Top             *int              `json:"top"`
	Path            string            `json:"path"`
	ClaudePath      string            `json:"claude_path"`
	CodexPath       string            `json:"codex_path"`
	OpenCodePath    string            `json:"opencode_path"`
	AmpPath         string            `json:"amp_path"`
	PIPath          string            `json:"pi_path"`
	AntigravityPath string            `json:"antigravity_path"`
	TokenLimit      configString      `json:"token_limit"`
	SessionLength   configString      `json:"session_length"`
	RefreshInterval configString      `json:"refresh_interval"`
	Speed           string            `json:"speed"`
	Fields          string            `json:"fields"`
	Budget          budgetConfig      `json:"budget"`
	Paths           map[string]string `json:"paths"`
}

type budgetConfig struct {
	Budget      *float64 `json:"budget"`
	MonthlyUSD  *float64 `json:"monthly_usd"`
	WeeklyUSD   *float64 `json:"weekly_usd"`
	DailyUSD    *float64 `json:"daily_usd"`
	Period      string   `json:"period"`
	TokenBudget *int64   `json:"token_budget"`
	Exit        *bool    `json:"exit"`
}

func (b *budgetConfig) UnmarshalJSON(data []byte) error {
	type raw budgetConfig
	var r raw
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&r); err != nil {
		return err
	}
	var trailing struct{}
	if err := dec.Decode(&trailing); !errors.Is(err, io.EOF) {
		if err == nil {
			return fmt.Errorf("unexpected trailing data in budget config")
		}
		return err
	}
	*b = budgetConfig(r)
	switch {
	case b.Budget != nil:
	case b.MonthlyUSD != nil:
		b.Budget = b.MonthlyUSD
		if b.Period == "" {
			b.Period = "month"
		}
	case b.WeeklyUSD != nil:
		b.Budget = b.WeeklyUSD
		if b.Period == "" {
			b.Period = "week"
		}
	case b.DailyUSD != nil:
		b.Budget = b.DailyUSD
		if b.Period == "" {
			b.Period = "day"
		}
	}
	return nil
}

type configString string

func (s *configString) UnmarshalJSON(data []byte) error {
	var str string
	if err := json.Unmarshal(data, &str); err == nil {
		*s = configString(str)
		return nil
	}
	var n float64
	if err := json.Unmarshal(data, &n); err == nil {
		*s = configString(strconv.FormatFloat(n, 'f', -1, 64))
		return nil
	}
	return fmt.Errorf("expected string or number")
}

func loadConfigFile(path string, required bool) (fileConfig, bool, error) {
	var cfg fileConfig
	if path == "" {
		return cfg, false, nil
	}
	info, err := os.Stat(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) && !required {
			return cfg, false, nil
		}
		return cfg, false, err
	}
	if !info.Mode().IsRegular() {
		return cfg, false, fmt.Errorf("config %s: must be a regular file", path)
	}
	f, err := os.Open(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) && !required {
			return cfg, false, nil
		}
		return cfg, false, err
	}
	defer f.Close()
	info, err = f.Stat()
	if err != nil {
		return cfg, false, err
	}
	if !info.Mode().IsRegular() {
		return cfg, false, fmt.Errorf("config %s: must be a regular file", path)
	}
	data, err := io.ReadAll(io.LimitReader(f, maxConfigBytes+1))
	if err != nil {
		return cfg, false, err
	}
	if len(data) > maxConfigBytes {
		return cfg, true, fmt.Errorf("config %s: exceeds maximum size of %d bytes", path, maxConfigBytes)
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&cfg); err != nil {
		return cfg, true, fmt.Errorf("parse config %s: %w", path, err)
	}
	var trailing struct{}
	if err := dec.Decode(&trailing); !errors.Is(err, io.EOF) {
		if err == nil {
			return cfg, true, fmt.Errorf("parse config %s: unexpected trailing JSON data", path)
		}
		return cfg, true, fmt.Errorf("parse config %s: %w", path, err)
	}
	return cfg, true, nil
}

func defaultConfigPath() (string, bool) {
	if path := os.Getenv("LLMUT_CONFIG"); path != "" {
		return path, true
	}
	if root := os.Getenv("XDG_CONFIG_HOME"); root != "" {
		return filepath.Join(root, "llmut", "config.json"), false
	}
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return "", false
	}
	return filepath.Join(home, ".config", "llmut", "config.json"), false
}
