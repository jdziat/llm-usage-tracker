package usage

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestLoadConfigFileOversized(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "huge.json")
	payload := `{"source":"` + strings.Repeat("a", maxConfigBytes+16) + `"}`
	if err := os.WriteFile(path, []byte(payload), 0o600); err != nil {
		t.Fatal(err)
	}
	_, _, err := loadConfigFile(path, true)
	if err == nil {
		t.Fatal("expected oversized config to fail, got nil")
	}
	if !strings.Contains(err.Error(), "exceeds maximum size") {
		t.Fatalf("error = %q, want size limit error", err.Error())
	}
}

func TestLoadConfigFileRejectsNonRegular(t *testing.T) {
	dir := t.TempDir()
	_, _, err := loadConfigFile(dir, true)
	if err == nil {
		t.Fatal("expected directory config path to fail, got nil")
	}
	if !strings.Contains(err.Error(), "regular file") {
		t.Fatalf("error = %q, want regular file error", err.Error())
	}
}

func TestLoadConfigFileRejectsUnknownFieldsAndTrailingData(t *testing.T) {
	cases := []struct {
		name string
		body string
	}{
		{"top-level unknown key", `{"budget_exit": true}`},
		{"nested budget unknown key", `{"budget": {"budget_exit": true}}`},
		{"trailing json object", `{"view":"daily"}{"view":"weekly"}`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "config.json")
			if err := os.WriteFile(path, []byte(tc.body), 0o600); err != nil {
				t.Fatal(err)
			}
			if _, _, err := loadConfigFile(path, true); err == nil {
				t.Fatalf("loadConfigFile(%s) succeeded, want error", tc.body)
			}
		})
	}
}

func TestConfigMissingExplicitVsDefault(t *testing.T) {
	dir := t.TempDir()
	missing := filepath.Join(dir, "does-not-exist.json")

	t.Run("missing default XDG config succeeds", func(t *testing.T) {
		t.Setenv("LLMUT_CONFIG", "")
		t.Setenv("XDG_CONFIG_HOME", filepath.Join(dir, "xdg"))
		cfg, ok, err := loadConfigFile(missing, false)
		if err != nil {
			t.Fatalf("loadConfigFile(required=false) error: %v", err)
		}
		if ok || cfg.View != "" {
			t.Fatalf("got ok=%v cfg=%+v, want ok=false empty", ok, cfg)
		}
		if _, _, _, err := parseArgs([]string{"daily"}); err != nil {
			t.Fatalf("parseArgs with missing default XDG config failed: %v", err)
		}
	})

	t.Run("missing explicit --config fails", func(t *testing.T) {
		t.Setenv("LLMUT_CONFIG", "")
		if _, _, _, err := parseArgs([]string{"--config", missing}); err == nil {
			t.Fatal("expected error for missing explicit --config, got nil")
		}
	})

	t.Run("empty explicit --config fails", func(t *testing.T) {
		t.Setenv("LLMUT_CONFIG", "")
		if _, _, _, err := parseArgs([]string{"--config", ""}); err == nil {
			t.Fatal("expected error for empty explicit --config, got nil")
		}
	})

	t.Run("missing LLMUT_CONFIG fails", func(t *testing.T) {
		t.Setenv("LLMUT_CONFIG", missing)
		if _, _, _, err := parseArgs([]string{"daily"}); err == nil {
			t.Fatal("expected error for missing LLMUT_CONFIG, got nil")
		}
	})
}
