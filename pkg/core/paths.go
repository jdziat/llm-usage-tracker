package core

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
)

const (
	maxGenericJSONBytes int64 = 16 << 20
	maxCodexConfigBytes int64 = 1 << 20
)

func DefaultSourcePaths(source string) []string {
	switch source {
	case SourceClaude:
		if v := os.Getenv("CLAUDE_CONFIG_DIR"); v != "" {
			return ExpandList(v, "projects")
		}
	case SourceCodex:
		if v := os.Getenv("CODEX_HOME"); v != "" {
			return ExpandList(v, "sessions")
		}
	case SourceOpenCode:
		if v := os.Getenv("OPENCODE_DATA_DIR"); v != "" {
			return ExpandList(v, "")
		}
	case SourceAmp:
		if v := os.Getenv("AMP_DATA_DIR"); v != "" {
			return ExpandList(v, "")
		}
	case SourcePI:
		if v := os.Getenv("PI_AGENT_DIR"); v != "" {
			return ExpandList(v, "")
		}
	case SourceAntigravity:
		if v := os.Getenv("ANTIGRAVITY_HOME"); v != "" {
			return ExpandList(v, "brain")
		}
	default:
		return nil
	}

	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return nil
	}
	switch source {
	case SourceClaude:
		return existing(filepath.Join(home, ".config", "claude", "projects"), filepath.Join(home, ".claude", "projects"))
	case SourceCodex:
		return existing(filepath.Join(home, ".codex", "sessions"))
	case SourceOpenCode:
		return existing(filepath.Join(home, ".local", "share", "opencode"))
	case SourceAmp:
		return existing(filepath.Join(home, ".local", "share", "amp"))
	case SourcePI:
		return existing(filepath.Join(home, ".pi", "agent", "sessions"))
	case SourceAntigravity:
		return existing(
			filepath.Join(home, ".gemini", "antigravity-cli", "brain"),
			filepath.Join(home, ".gemini", "antigravity", "brain"),
		)
	default:
		return nil
	}
}

func existing(paths ...string) []string {
	out := make([]string, 0, len(paths))
	for _, p := range paths {
		if st, err := os.Stat(p); err == nil && st.IsDir() {
			out = append(out, p)
		}
	}
	return out
}

func ExpandList(v, appendDir string) []string {
	home, err := os.UserHomeDir()
	if err != nil {
		home = ""
	}
	var out []string
	for _, part := range strings.Split(v, ",") {
		p := strings.TrimSpace(part)
		if p == "" {
			continue
		}
		if p == "~" {
			if home == "" {
				continue
			}
			p = home
		} else if strings.HasPrefix(p, "~/") {
			if home == "" {
				continue
			}
			p = filepath.Join(home, strings.TrimPrefix(p, "~/"))
		}
		if appendDir != "" {
			if st, err := os.Stat(filepath.Join(p, appendDir)); err == nil && st.IsDir() {
				p = filepath.Join(p, appendDir)
			}
		}
		out = append(out, p)
	}
	return out
}

func discoverFiles(roots []string, want func(string) bool, tolerant bool) ([]string, error) {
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
				name := d.Name()
				if name == ".git" || name == "node_modules" || name == "memory" {
					return filepath.SkipDir
				}
				return nil
			}
			if !d.Type().IsRegular() {
				return nil
			}
			if want(path) {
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

func readRegularFileLimited(path string, maxBytes int64) ([]byte, error) {
	f, err := openRegularFile(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if st.Size() > maxBytes {
		return nil, fmt.Errorf("file %s exceeds %d byte limit", path, maxBytes)
	}
	b, err := io.ReadAll(io.LimitReader(f, maxBytes+1))
	if err != nil {
		return nil, err
	}
	if int64(len(b)) > maxBytes {
		return nil, fmt.Errorf("file %s exceeds %d byte limit", path, maxBytes)
	}
	return b, nil
}

func DetectCodexSpeed() string {
	for _, root := range DefaultSourcePaths(SourceCodex) {
		config := strings.TrimSuffix(root, "/sessions") + "/config.toml"
		b, err := readRegularFileLimited(config, maxCodexConfigBytes)
		if err == nil {
			s := strings.ToLower(string(b))
			if strings.Contains(s, `service_tier = "priority"`) || strings.Contains(s, `service_tier = "fast"`) {
				return "fast"
			}
		}
	}
	return "standard"
}
