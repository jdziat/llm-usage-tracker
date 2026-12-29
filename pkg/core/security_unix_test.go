//go:build unix

package core

import (
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
)

func TestOpenRegularFileAndDiscoverSkipFIFO(t *testing.T) {
	root := t.TempDir()
	fifoPath := filepath.Join(root, "trap.jsonl")
	if err := syscall.Mkfifo(fifoPath, 0o600); err != nil {
		t.Fatalf("mkfifo: %v", err)
	}

	if f, err := openRegularFile(fifoPath); err == nil {
		f.Close()
		t.Fatal("openRegularFile opened FIFO, want error")
	}

	got, err := discoverFiles([]string{root}, func(p string) bool { return strings.HasSuffix(p, ".jsonl") }, false)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 0 {
		t.Fatalf("discoverFiles returned FIFO: %v", got)
	}
}

func TestDiscoverFilesStrictFailsOnUnreadableDir(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root bypasses directory permission checks")
	}
	root := t.TempDir()
	locked := filepath.Join(root, "locked")
	if err := os.MkdirAll(locked, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(locked, 0o000); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = os.Chmod(locked, 0o755)
	})

	if _, err := discoverFiles([]string{root}, func(p string) bool { return strings.HasSuffix(p, ".jsonl") }, false); err == nil {
		t.Fatal("discoverFiles with tolerant=false succeeded on unreadable dir, want error")
	}
	if _, err := discoverFiles([]string{root}, func(p string) bool { return strings.HasSuffix(p, ".jsonl") }, true); err != nil {
		t.Fatalf("discoverFiles with tolerant=true failed: %v", err)
	}
	if _, err := discoverAntigravityFiles([]string{root}, false); err == nil {
		t.Fatal("discoverAntigravityFiles with tolerant=false succeeded on unreadable dir, want error")
	}
	if _, err := discoverAntigravityFiles([]string{root}, true); err != nil {
		t.Fatalf("discoverAntigravityFiles with tolerant=true failed: %v", err)
	}
}
