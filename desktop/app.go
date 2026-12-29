package main

import (
	"context"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/jdziat/llm-usage-tracker/pkg/core"
	"github.com/wailsapp/wails/v3/pkg/application"
)

// watchInterval is how often the live watcher polls source directory mtimes. Kept
// short enough to feel live but long enough to avoid churning the disk.
const (
	watchInterval    = 3 * time.Second
	maxConcurrentIPC = 4
	maxWatchDepth    = 16
	maxWatchEntries  = 50000
)

// UsageService is the Wails-bound bridge to the core data engine. Methods are
// exposed to the frontend through Wails v3 bound service calls.
type UsageService struct {
	semInit             sync.Once
	sem                 chan struct{}
	sourcePathsOverride map[string][]string
}

// NewUsageService constructs a UsageService with bounded IPC concurrency.
func NewUsageService() *UsageService {
	return &UsageService{
		sem: make(chan struct{}, maxConcurrentIPC),
	}
}

func (s *UsageService) acquire(ctx context.Context) (func(), error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	s.semInit.Do(func() {
		if s.sem == nil {
			s.sem = make(chan struct{}, maxConcurrentIPC)
		}
	})
	select {
	case s.sem <- struct{}{}:
		if err := ctx.Err(); err != nil {
			<-s.sem
			return nil, err
		}
		return func() { <-s.sem }, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

func (s *UsageService) sanitizeQuery(q core.Query) (core.Query, error) {
	if q.Location == nil {
		q.Location = time.Local
	}
	if q.Top < 0 {
		return core.Query{}, fmt.Errorf("invalid top %d: must be non-negative", q.Top)
	}
	if q.SessionLength < 0 {
		return core.Query{}, fmt.Errorf("invalid session length %v: must be non-negative", q.SessionLength)
	}

	allowed := core.AllSources()
	allowedSet := make(map[string]struct{}, len(allowed))
	for _, src := range allowed {
		allowedSet[src] = struct{}{}
	}

	if len(q.Sources) == 0 {
		q.Sources = allowed
	} else {
		dedup := make([]string, 0, len(q.Sources))
		seen := make(map[string]struct{}, len(q.Sources))
		for _, src := range q.Sources {
			if _, ok := allowedSet[src]; !ok {
				return core.Query{}, fmt.Errorf("unknown source %q", src)
			}
			if _, dup := seen[src]; dup {
				continue
			}
			seen[src] = struct{}{}
			dedup = append(dedup, src)
		}
		q.Sources = dedup
	}

	q.SourcePaths = nil
	if s != nil && len(s.sourcePathsOverride) > 0 {
		override := make(map[string][]string, len(s.sourcePathsOverride))
		for k, v := range s.sourcePathsOverride {
			cp := make([]string, len(v))
			copy(cp, v)
			override[k] = cp
		}
		q.SourcePaths = override
	}
	q.Tolerant = true
	return q, nil
}

// GetUsage loads and aggregates usage for a query sent from the frontend.
//
// The frontend cannot send a *time.Location over the JSON bridge, so q.Location
// arrives nil; default it to local time the same way the CLI does in parseArgs.
// Without this, filterEvents calls time.Time.In(nil) and panics on the first
// event, invisible on a machine with no logs and fatal on one with real usage.
func (s *UsageService) GetUsage(ctx context.Context, q core.Query) (core.Result, error) {
	clean, err := s.sanitizeQuery(q)
	if err != nil {
		return core.Result{}, err
	}
	release, err := s.acquire(ctx)
	if err != nil {
		return core.Result{}, err
	}
	defer release()
	return core.LoadAndAggregate(clean, nil)
}

// CompareUsage diffs a current query against a baseline query, mirroring the
// CLI's --compare path. Both queries arrive over the JSON bridge with a nil
// Location, so default each to local time before handing off to core; without
// it filterEvents panics in time.Time.In(nil) as in GetUsage.
func (s *UsageService) CompareUsage(ctx context.Context, q core.Query, baseline core.Query) (core.DiffResult, error) {
	clean, err := s.sanitizeQuery(q)
	if err != nil {
		return core.DiffResult{}, err
	}
	cleanBaseline, err := s.sanitizeQuery(baseline)
	if err != nil {
		return core.DiffResult{}, err
	}
	release, err := s.acquire(ctx)
	if err != nil {
		return core.DiffResult{}, err
	}
	defer release()
	return core.LoadAndCompare(clean, cleanBaseline, nil)
}

// ListSources returns the source identifiers the UI can filter by.
func (*UsageService) ListSources() []string {
	return core.AllSources()
}

// startUsageWatch polls the resolved source directories on an interval and emits a
// "usage:changed" event to the frontend whenever any source's newest mtime
// advances, so the UI can refetch. It returns immediately; the poll loop runs
// in a background goroutine until the Wails application context is cancelled.
func startUsageWatch(app *application.App) {
	go func() {
		ctx := app.Context()
		ticker := time.NewTicker(watchInterval)
		defer ticker.Stop()
		// The candidate root set is fixed for the run (it derives from the home
		// dir + built-in source layout), so resolve it once; only the mtimes
		// beneath those roots change tick to tick.
		roots := resolvedSourceRoots()
		prev := snapshotMtimes(ctx, roots)
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				cur := snapshotMtimes(ctx, roots)
				if ctx.Err() != nil {
					return
				}
				if mtimesChanged(prev, cur) {
					prev = cur
					app.Event.Emit("usage:changed", nil)
				}
			}
		}
	}()
}

// resolvedSourceRoots returns the deduplicated set of directories that back all
// known sources, using the same resolution the core engine uses for reads.
func resolvedSourceRoots() []string {
	seen := map[string]struct{}{}
	var roots []string
	for _, source := range core.AllSources() {
		for _, p := range core.DefaultSourcePaths(source) {
			if p == "" {
				continue
			}
			if _, ok := seen[p]; ok {
				continue
			}
			seen[p] = struct{}{}
			roots = append(roots, p)
		}
	}
	return roots
}

// snapshotMtimes walks each root and records the newest file modification time
// seen beneath it, keyed by root. Roots that don't exist or are empty are
// recorded as the zero time so they still participate in change detection (a
// directory appearing or its first file landing is a change). Pure and
// display-free so it can be unit tested.
func snapshotMtimes(ctx context.Context, roots []string) map[string]time.Time {
	out := make(map[string]time.Time, len(roots))
	for _, root := range roots {
		if ctx != nil && ctx.Err() != nil {
			return out
		}
		if root == "" {
			continue
		}
		var newest time.Time
		visited := 0
		_ = filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
			if ctx != nil && ctx.Err() != nil {
				return fs.SkipAll
			}
			if err != nil {
				return nil
			}
			if path == root {
				return nil
			}
			visited++
			if visited > maxWatchEntries {
				return fs.SkipAll
			}
			rel, relErr := filepath.Rel(root, path)
			if relErr != nil {
				return nil
			}
			depth := strings.Count(rel, string(os.PathSeparator)) + 1
			if d.IsDir() {
				if depth >= maxWatchDepth {
					return filepath.SkipDir
				}
				switch d.Name() {
				case ".git", "node_modules", "memory", "steps", "messages", "chunks", "scratch", ".user_uploaded":
					return filepath.SkipDir
				}
				return nil
			}
			if depth > maxWatchDepth {
				return nil
			}
			if !d.Type().IsRegular() {
				return nil
			}
			info, statErr := d.Info()
			if statErr != nil {
				return nil
			}
			if mt := info.ModTime(); mt.After(newest) {
				newest = mt
			}
			return nil
		})
		if ctx != nil && ctx.Err() != nil {
			return out
		}
		out[root] = newest
	}
	return out
}

// mtimesChanged reports whether two mtime snapshots differ: any root added,
// removed, or whose newest mtime advanced counts as a change. Pure and
// display-free so it can be unit tested.
func mtimesChanged(prev, cur map[string]time.Time) bool {
	if len(prev) != len(cur) {
		return true
	}
	for root, mt := range cur {
		old, ok := prev[root]
		if !ok || !mt.Equal(old) {
			return true
		}
	}
	return false
}
