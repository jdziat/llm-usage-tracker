package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"sync"
	"testing"
	"time"

	"github.com/jdziat/llm-usage-tracker/pkg/core"
)

func writeClaudeFixture(t *testing.T, dir, ts string, input, output int) {
	t.Helper()
	proj := filepath.Join(dir, "claude")
	if err := os.MkdirAll(proj, 0o755); err != nil {
		t.Fatal(err)
	}
	line := fmt.Sprintf(
		`{"requestId":"r1","type":"assistant","timestamp":%q,"cwd":"/work/demo","sessionId":"s1","message":{"role":"assistant","model":"claude-opus-4-8","usage":{"input_tokens":%d,"output_tokens":%d,"cache_creation_input_tokens":0,"cache_read_input_tokens":0}}}`,
		ts, input, output,
	)
	if err := os.WriteFile(filepath.Join(proj, "s.jsonl"), []byte(line+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
}

// TestGetUsageDefaultsNilLocation reproduces the frontend's call shape: a Query
// with a nil Location (the JSON bridge can't carry *time.Location) over a source
// that has events. Without the GetUsage guard this panics in filterEvents
// (time.Time.In(nil)); with it, aggregation succeeds.
func TestGetUsageDefaultsNilLocation(t *testing.T) {
	dir := t.TempDir()
	writeClaudeFixture(t, dir, "2026-06-09T10:00:00Z", 1000, 500)

	svc := NewUsageService()
	svc.sourcePathsOverride = map[string][]string{core.SourceClaude: {dir}}

	q := core.Query{
		Sources: []string{core.SourceClaude},
		View:    "summary",
		Order:   "desc",
		Mode:    "auto",
		Speed:   "standard",
		// Location intentionally nil, matching what the frontend sends.
	}
	res, err := svc.GetUsage(context.Background(), q)
	if err != nil {
		t.Fatalf("GetUsage returned error: %v", err)
	}
	if len(res.Rows) == 0 {
		t.Fatal("expected at least one row from the fixture")
	}
	if res.Totals.Input != 1000 || res.Totals.Output != 500 {
		t.Fatalf("unexpected totals: %+v", res.Totals)
	}
}

func TestUsageServiceSanitizesIPCQuery(t *testing.T) {
	safeDir := t.TempDir()
	evilDir := t.TempDir()
	writeClaudeFixture(t, safeDir, "2026-06-09T10:00:00Z", 100, 50)
	writeClaudeFixture(t, evilDir, "2026-06-09T10:00:00Z", 9999, 8888)

	t.Run("sanitizeQuery clears caller SourcePaths and normalizes fields", func(t *testing.T) {
		svc := NewUsageService()
		clean, err := svc.sanitizeQuery(core.Query{
			Sources:     []string{core.SourceCodex, core.SourceClaude, core.SourceCodex},
			SourcePaths: map[string][]string{core.SourceClaude: {evilDir}},
		})
		if err != nil {
			t.Fatalf("sanitizeQuery returned error: %v", err)
		}
		if clean.SourcePaths != nil {
			t.Fatalf("expected caller SourcePaths to be cleared, got %v", clean.SourcePaths)
		}
		wantSources := []string{core.SourceCodex, core.SourceClaude}
		if !reflect.DeepEqual(clean.Sources, wantSources) {
			t.Fatalf("Sources = %v, want %v", clean.Sources, wantSources)
		}
		if !clean.Tolerant {
			t.Fatal("expected Tolerant to be forced true")
		}
		if clean.Location != time.Local {
			t.Fatalf("Location = %v, want time.Local", clean.Location)
		}

		emptyClean, err := svc.sanitizeQuery(core.Query{})
		if err != nil {
			t.Fatalf("sanitizeQuery(empty) returned error: %v", err)
		}
		if !reflect.DeepEqual(emptyClean.Sources, core.AllSources()) {
			t.Fatalf("empty Sources = %v, want %v", emptyClean.Sources, core.AllSources())
		}
	})

	svc := NewUsageService()
	svc.sourcePathsOverride = map[string][]string{core.SourceClaude: {safeDir}}

	t.Run("injected SourcePaths ignored by GetUsage and CompareUsage", func(t *testing.T) {
		q := core.Query{
			Sources:     []string{core.SourceClaude, core.SourceClaude},
			SourcePaths: map[string][]string{core.SourceClaude: {evilDir}},
			View:        "summary",
		}
		res, err := svc.GetUsage(context.Background(), q)
		if err != nil {
			t.Fatalf("GetUsage returned error: %v", err)
		}
		if res.Totals.Input != 100 || res.Totals.Output != 50 {
			t.Fatalf("GetUsage read injected SourcePaths: totals = %+v, want input=100 output=50", res.Totals)
		}

		diff, err := svc.CompareUsage(context.Background(), q, q)
		if err != nil {
			t.Fatalf("CompareUsage returned error: %v", err)
		}
		if diff.CurrentTotals.Input != 100 || diff.BaselineTotals.Input != 100 {
			t.Fatalf("CompareUsage read injected SourcePaths: current=%+v baseline=%+v", diff.CurrentTotals, diff.BaselineTotals)
		}
	})

	t.Run("unknown source rejected", func(t *testing.T) {
		_, err := svc.GetUsage(context.Background(), core.Query{
			Sources: []string{core.SourceClaude, "not-a-source"},
			View:    "summary",
		})
		if err == nil {
			t.Fatal("expected error for unknown source in GetUsage")
		}

		valid := core.Query{Sources: []string{core.SourceClaude}, View: "summary"}
		bad := core.Query{Sources: []string{"evil"}, View: "summary"}
		if _, err := svc.CompareUsage(context.Background(), valid, bad); err == nil {
			t.Fatal("expected error for unknown source in CompareUsage baseline")
		}
	})

	t.Run("negative Top and SessionLength rejected", func(t *testing.T) {
		if _, err := svc.GetUsage(context.Background(), core.Query{
			Sources: []string{core.SourceClaude},
			Top:     -1,
		}); err == nil {
			t.Fatal("expected error for negative Top")
		}

		if _, err := svc.GetUsage(context.Background(), core.Query{
			Sources:       []string{core.SourceClaude},
			SessionLength: -time.Second,
		}); err == nil {
			t.Fatal("expected error for negative SessionLength")
		}

		valid := core.Query{Sources: []string{core.SourceClaude}}
		if _, err := svc.CompareUsage(context.Background(), valid, core.Query{
			Sources: []string{core.SourceClaude},
			Top:     -5,
		}); err == nil {
			t.Fatal("expected error for negative Top in CompareUsage baseline")
		}
	})
}

func TestUsageServiceBoundsConcurrencyAndRespectsContext(t *testing.T) {
	dir := t.TempDir()
	writeClaudeFixture(t, dir, "2026-06-09T10:00:00Z", 200, 100)

	q := core.Query{
		Sources: []string{core.SourceClaude},
		View:    "summary",
	}

	t.Run("pre-cancelled context returns immediately", func(t *testing.T) {
		svc := NewUsageService()
		svc.sourcePathsOverride = map[string][]string{core.SourceClaude: {dir}}

		ctx, cancel := context.WithCancel(context.Background())
		cancel()

		if _, err := svc.GetUsage(ctx, q); !errors.Is(err, context.Canceled) {
			t.Fatalf("GetUsage err = %v, want context.Canceled", err)
		}
		if _, err := svc.CompareUsage(ctx, q, q); !errors.Is(err, context.Canceled) {
			t.Fatalf("CompareUsage err = %v, want context.Canceled", err)
		}
	})

	t.Run("blocks when semaphore full and unblocks on timeout or release", func(t *testing.T) {
		svc := NewUsageService()
		svc.sourcePathsOverride = map[string][]string{core.SourceClaude: {dir}}

		// Saturate all semaphore slots.
		for i := 0; i < maxConcurrentIPC; i++ {
			svc.sem <- struct{}{}
		}

		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Millisecond)
		defer cancel()
		if _, err := svc.GetUsage(ctx, q); !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("GetUsage with saturated semaphore err = %v, want context.DeadlineExceeded", err)
		}

		// Start a call that waits for a slot, then release one slot.
		done := make(chan error, 1)
		go func() {
			_, err := svc.GetUsage(context.Background(), q)
			done <- err
		}()
		time.Sleep(15 * time.Millisecond)
		<-svc.sem

		select {
		case err := <-done:
			if err != nil {
				t.Fatalf("waiting GetUsage failed after slot release: %v", err)
			}
		case <-time.After(2 * time.Second):
			t.Fatal("waiting GetUsage did not complete after releasing semaphore slot")
		}

		// Drain remaining held slots.
		for i := 0; i < maxConcurrentIPC-1; i++ {
			<-svc.sem
		}
	})

	t.Run("zero-value service handles concurrent callers safely", func(t *testing.T) {
		svc := &UsageService{
			sourcePathsOverride: map[string][]string{core.SourceClaude: {dir}},
		}
		var wg sync.WaitGroup
		errs := make(chan error, 8)
		for i := 0; i < 8; i++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				res, err := svc.GetUsage(context.Background(), q)
				if err != nil {
					errs <- err
					return
				}
				if res.Totals.Input != 200 {
					errs <- fmt.Errorf("unexpected input total: %d", res.Totals.Input)
				}
			}()
		}
		wg.Wait()
		close(errs)
		for err := range errs {
			t.Fatalf("concurrent GetUsage error: %v", err)
		}
	})
}

func TestGetUsageIncludesEndOfDayEvents(t *testing.T) {
	dir := t.TempDir()
	eventLocal := time.Date(2026, 6, 9, 10, 0, 0, 0, time.Local)
	writeClaudeFixture(t, dir, eventLocal.Format(time.RFC3339), 750, 250)

	svc := NewUsageService()
	svc.sourcePathsOverride = map[string][]string{core.SourceClaude: {dir}}

	dayStart := time.Date(2026, 6, 9, 0, 0, 0, 0, time.Local)
	dayEnd := time.Date(2026, 6, 9, 23, 59, 59, int(999*time.Millisecond), time.Local)

	// End-of-day Until includes the 10:00:00 local event.
	res, err := svc.GetUsage(context.Background(), core.Query{
		Sources: []string{core.SourceClaude},
		Since:   dayStart,
		Until:   dayEnd,
		View:    "summary",
	})
	if err != nil {
		t.Fatalf("GetUsage(end-of-day) returned error: %v", err)
	}
	if res.Totals.Input != 750 || res.Totals.Output != 250 {
		t.Fatalf("expected 10:00 local event to be included, got totals %+v", res.Totals)
	}

	// Start-of-day Until excludes the 10:00:00 local event, demonstrating why
	// the frontend sends end-of-day timestamps for Until.
	excluded, err := svc.GetUsage(context.Background(), core.Query{
		Sources: []string{core.SourceClaude},
		Since:   dayStart,
		Until:   dayStart,
		View:    "summary",
	})
	if err != nil {
		t.Fatalf("GetUsage(start-of-day) returned error: %v", err)
	}
	if excluded.Totals.Input != 0 || excluded.Totals.Output != 0 {
		t.Fatalf("expected start-of-day Until to exclude 10:00 event, got totals %+v", excluded.Totals)
	}
}
