# Technical Architecture: llmut Desktop (Wails) and Core API Extraction

**Status:** Proposal · **Audience:** skeptical CTO · **Grounded in:** repo @ commit `7540ae6`, all of `internal/usage/*.go`, the 7 test files, `go.mod`, `.goreleaser.yaml`, `.github/workflows/*`, `CONTRIBUTING.md`.

This document records seven decisions and weighs each on cost and maintainability. Every decision keeps `go install github.com/jdziat/llm-usage-tracker/cmd/llmut@latest` resolving to stdlib only so the zero-dependency CLI contract in CONTRIBUTING holds.

---

## Decision 1: Wails v3 (not v2)

> **Implementation status (P3+):** **implemented on Wails v3 (alpha.98).** An earlier interim build shipped on v2 because v3 appeared uncompilable here. The real blocker was not a missing library. WebKitGTK 6.0 and GTK4 were installed all along, and a conda `pkg-config` shim on `PATH` shadowed the system one and hid them. Setting `PKG_CONFIG=/usr/bin/pkg-config` (or disabling conda base auto-activation) fixed the environment, so the v3 migration proceeded as the ~1-day mechanical change described here. The Wails surface is confined to `desktop/main.go` plus one `app.Event.Emit` call in `desktop/app.go`; `app.go` is otherwise pure `pkg/core`. The runtime API references below are the v3 surface that now ships.

**Pick: Wails v3 (alpha).**

| Factor | v2 (stable) | v3 (alpha) | Verdict |
|---|---|---|---|
| Stability | Battle-tested | Alpha, API "reasonably stable" June 2026 | v2 wins, but see risk math |
| Multi-window | Single-window centric | Native multi-window | v3 (detached "live statusline" mini-window + main dashboard) |
| Build system | Hidden/magic `wails build` | Taskfile-orchestrated, transparent | v3 (auditable, fits a project that prizes build hygiene) |
| App API | Global, implicit | Procedural (`application.New`) | v3 (cleaner to wrap one Go service struct) |
| Binding model | Reflection over bound structs | Same model, improved codegen | Parity |

**Justification.** The alpha risk is real, but it is **bounded by our architecture, not by Wails**. Per Decision 2, the entire Wails surface lives in a *separate module* that no CLI user ever compiles. A v3 breaking change touches `desktop/` only. It cannot regress the CLI or break existing tests, and `go install` of the binary is untouched. The blast radius of "alpha" is one directory. Against that capped downside, v3 delivers two required features. First is a **detached always-on-top statusline window** (the GUI analogue of `llmut statusline`, the app's most-used surface). Second is a **transparent Taskfile build** we can read and pin. Choosing v2 to dodge alpha risk would forfeit multi-window for a risk we have already isolated. If v3 alpha proves unworkable mid-build, the fallback is mechanical. The backend is plain `core.LoadAndAggregate` calls behind a thin `app.go`, so dropping to v2 is a rewrite of `main.go` and binding glue (~1 day) with zero change to `pkg/core` or the CLI.

**Pin policy.** `desktop/go.mod` pins an exact Wails v3 commit/tag (not `@latest`), and upgrades are deliberate PRs gated by `desktop-ci.yml`.

---

## Decision 2: Repo restructure (multi-module and dev-only `go.work`)

**Pick.** Use two modules in one repo joined by a gitignored `go.work`. Reject build tags and reject a same-module second `cmd/`.

**Why the alternatives fail.** Build tags (`//go:build wails`) gate *compilation, not the dependency graph*. The instant Wails appears in any `require`, it lands in `go.mod`/`go.sum` for **every** consumer, and `go install .../cmd/llmut@latest` downloads webview2/webkit bindings even though the tag excludes the files from the build. A second `cmd/llmut-gui/` in the existing module has the same fatal flaw. One `go.mod` means Wails is a require of the whole module, so `go install` of *any* `cmd/` pulls the full graph. Both break the README install promise and the CONTRIBUTING zero-dep policy. Only a **separate module** quarantines the dependency graph.

**Hard blocker this forces.** The core today lives in `internal/usage`, and Go's `internal/` rule forbids a second module from importing it. **The data core must be promoted out of `internal/`.**

### Directory tree

```
llm-usage-tracker/                         module 1 — STAYS ZERO-DEP
├── go.mod                                 # github.com/jdziat/llm-usage-tracker — no require block
├── go.sum                                 # MUST stay empty/absent (CI-asserted)
├── cmd/llmut/main.go                      # CLI entry, stdlib only
├── pkg/core/                              # NEW exported data API (stdlib only)
│   ├── query.go                           # Query, Result, Warning, Progress, LoadAndAggregate
│   ├── types.go                           # Tokens, Event, Row, ModelBreakdown (moved verbatim)
│   ├── parse.go  paths.go  pricing.go     # moved verbatim (cfg→Query rename only)
│   ├── aggregate.go  jsonutil.go          # moved verbatim
│   └── *_test.go                          # moved with the code they test
├── internal/usage/                        # CLI-PRIVATE render + arg-parse (stdlib only)
│   ├── cli.go                             # Run, parseArgs (→ Query+RenderOptions), renderReport
│   ├── report.go  live.go  progress.go    # presentation; progress becomes a callback sink
│   └── *_test.go
├── desktop/                               module 2 — OWNS ALL WAILS DEPS
│   ├── go.mod                             # github.com/jdziat/llm-usage-tracker/desktop
│   ├── go.sum                             # webview2/webkit + build tooling quarantined HERE
│   ├── main.go                            # application.New(...) (Wails v3)
│   ├── app.go                             # UsageService wrapping core.LoadAndAggregate
│   ├── Taskfile.yml  wails.json
│   └── frontend/                          # Vite + Svelte (Decision 4)
├── go.work                                # GITIGNORED — use ./ ./desktop, dev convenience
├── go.work.sum                            # GITIGNORED
└── .goreleaser.yaml  .github/workflows/
```

### go.mod layout

```
// ./go.mod                                  // UNCHANGED — the contract
module github.com/jdziat/llm-usage-tracker
go 1.25
// (no require block, ever)

// ./desktop/go.mod
module github.com/jdziat/llm-usage-tracker/desktop
go 1.25
require (
    github.com/jdziat/llm-usage-tracker v0.x   // resolves to pkg/core
    github.com/wailsapp/wails/v3 vX.Y.Z         // pinned exact
)
```

**Why this wins.** `pkg/core` is exported, so `desktop/` legally imports it. Wails and native deps live only in `desktop/go.sum`. Root `go.mod` stays empty of requires, so `go install .../cmd/llmut@latest` resolves module 1 alone. The README claim and CONTRIBUTING policy survive **verbatim**.

**The `go.work` trap.** `go.work` is local-dev only and **gitignored**. Committing it would make root `go build ./...` pull desktop deps in some toolchain configs and re-contaminate the graph. CI for module 1 runs with **`GOWORK=off`** plus a hard assertion (Decision 5) that fails the build if a require ever appears. Add `/go.work`, `/go.work.sum`, `desktop/build/bin/`, `desktop/frontend/node_modules/`, and `desktop/frontend/dist/` to `.gitignore`.

**Accepted trade-off.** The desktop module references a *published* core version for clean from-source builds, or uses the workspace/`replace` locally. End users build `desktop/` from source via its Taskfile and never `go install` it.

---

## Decision 3: Core API extraction (CLI behavior and tests stay green)

**Pick.** Split `Config` into a **data** struct (`Query`) and a **presentation** struct (`RenderOptions`). Extract one pure function `LoadAndAggregate`. Make `Run` a thin orchestrator and collapse `runLive` onto the new core.

### Concrete signatures (in `pkg/core`)

```go
package core

type Query struct {
    Sources       []string
    SourcePaths   map[string][]string
    Since, Until  time.Time
    Location      *time.Location
    View          string         // daily|weekly|monthly|session|summary|blocks
    Project, ID   string
    Order         string         // asc|desc
    Top           int
    StartOfWeek   string          // monday|sunday
    Mode          string          // auto|calculate|display
    Speed         string          // auto|standard|fast
    Instances     bool
    Active, Recent bool
    SessionLength time.Duration
}

type Warning struct{ Source, Message string }
type Progress func(stage string)            // nil in headless/Wails/test contexts

type Result struct {
    View     string
    Rows     []Row
    Totals   Tokens                          // computed once; kills the dup sum loops
    Warnings []Warning
}

// The single reusable entry point. Zero io.Writer, zero formatting.
func LoadAndAggregate(q Query, onProgress Progress) (Result, error)
```

`LoadAndAggregate` runs today's `loadEvents` loop followed by the cost-recompute pass (parse.go:47-51, conditions carried **intact**) and `aggregate`. Every `cfg.progress.Set/Done` call becomes `if onProgress != nil { onProgress(stage) }`. It sums `Totals` once and deletes the ad-hoc loops in `writeJSON` (report.go:22) and `writeHTML` (report.go:137).

### Presentation stays CLI-local (`internal/usage`)

```go
type RenderOptions struct {
    Format     string  // table|pretty|json|csv|html
    OutputPath string
    Breakdown  bool
    Compact    bool
    TokenLimit int64
    Debug      bool
}
func Render(w io.Writer, res core.Result, q core.Query, opts RenderOptions) error
```

`Render` is the existing `renderReport`/`writeTable`/`writePrettyTable`/`writeJSON`/`writeCSV`/`writeHTML`/`writeStatusline` dispatch, re-typed to take `Result` instead of `([]Row, []string)`. Render reads `q.View`/`q.StartOfWeek`/`q.SessionLength` for `keyHeader`/`title`/statusline labels. `writeStatusline` reads `q.SessionLength` (data) and `opts.TokenLimit` (presentation), so both are available with no coupling.

`Run` collapses to:
```go
func Run(args []string, stdout, stderr io.Writer) error {
    q, opts, live, err := parseArgs(args)           // now returns the two structs + live flag
    // help, statusline-rewrite, blocks→claude resolution all happen INSIDE parseArgs
    if live { return runLive(q, opts, stdout, stderr, stop) }
    var onProgress core.Progress
    if opts.progressEnabled && writerIsTerminal(stderr) { /* wire spinner */ }
    res, err := core.LoadAndAggregate(q, onProgress)
    for _, w := range res.Warnings { if opts.Debug { fmt.Fprintln(stderr, "warning:", w.Message) } }
    return Render(out, res, q, opts)
}
```
`runLive` becomes a loop over `LoadAndAggregate` + `Render`. That deletes the **duplicated load/aggregate/render pipeline** that currently lives in both `Run` and `live.go:23-34`.

### Migration that keeps tests green

The 7 test files pin exact call shapes I must preserve or update in lockstep:
- `aggregate_test.go` / `parse_test.go` call **`aggregate(events, Config{View:..., Sources:..., Location:..., Order:..., Top:...})`** with positional `Config` literals.
- `cli_test.go` calls **`parseArgs(args)`** and reads **`cfg.Since`**.
- `report_test.go` calls **`writeCSV(&buf, Config{}, rows)`** and **`writeHTML(..., Config{View:"daily"}, rows, []string{...})`**.
- `live_test.go` constructs a full **`Config{...}`** and calls **`runLive(cfg, ...)`**.

**Three-step strategy (`go test ./...` passes after every step):**

1. **Move data files to `pkg/core` with the field set unchanged.** Define `type Query = ...` and keep aggregators/readers taking the data struct. Because all data fields the tests set (`View, Sources, Location, Order, Top, Mode, SessionLength, Speed, StartOfWeek`) are the data subset, the test `Config{...}` literals rewrite mechanically to `core.Query{...}` **with identical field names**. That is a `gofmt`-clean rename with no semantic change. The aggregate/parse tests move alongside the code into `pkg/core` and assert on the same `Row` values.
2. **Introduce `LoadAndAggregate` and `Render`; rewrite `Run`/`runLive` to call them.** `report_test.go` and `live_test.go` stay in `internal/usage`; their `Config{}` literals become `core.Query{}` + `RenderOptions{}` pairs. The CSV and HTML byte output is **unchanged** because `csvRow` and `writeHTMLRow` keep the same column set. Only the function parameter types change.
3. **Delete the old `Config` god-struct and the unexported `progress` field.** Confirm `staticcheck`/`go vet` clean and `gofmt -l` empty.

### Two behavior-preservation watch-items

- **`--format json` warnings field changes type** from `[]string` to `[]core.Warning`. To keep `--format json` byte-stable for existing scripts, **marshal `Warning` as its `Message` string** via a custom `MarshalJSON` (emitting the same `"source: message"` form `loadEvents` builds today at parse.go:36). `Result` carries the same JSON tags as the old `jsonReport` (`view`/`data`/`totals`/`warnings`) so the JSON schema stays identical.
- **The `Debug`-gated `continue`** in `readClaude`/`readCodex` (parse.go:114,180) that tolerates malformed files must carry into `pkg/core`. It moves behind a `q`-adjacent flag (e.g. `Query.Tolerant bool`, set from `--debug` by `parseArgs`) so the GUI can opt in too. Malformed-file behavior is unchanged.

**Net.** Almost 100% of `aggregate.go`, `pricing.go`, `paths.go`, `jsonutil.go`, and the readers reuse verbatim (only the param *type* renames from `Config` to `Query`). The `Row`/`Tokens`/`Event` types already carry JSON tags and **become the Wails-marshaled DTOs as-is**.

---

## Decision 4: Frontend (Svelte 5, Vite, and uPlot over Wails v3 bindings and events)

**Pick.** Use Svelte 5 (runes) with Vite and TypeScript. Render charts via uPlot and hand-roll virtualized tables. Reject React because it brings a heavier runtime and more ceremony for a single-author data tool. Reject SolidJS for its smaller ecosystem and marginal gain over Svelte 5 runes. Reject chart mega-libs like Chart.js or ECharts for the primary time-series.

**Rationale.**
- **Svelte 5** compiles to minimal JS with no virtual-DOM runtime. The dashboard ships small and starts fast inside the webview, which matters because Wails embeds the frontend in the binary. Runes give fine-grained reactivity for a live-updating numbers grid without a state-management library.
- **uPlot** renders tens of thousands of cost/token time-series points at 60fps in a few KB, which meets the "data-dense" requirement and stays far lighter than ECharts/Chart.js. It pairs with the planned CLI **sparkline/trend** feature using the same bucketed series with two renderers.
- **Tables hand-rolled and virtualized.** The dashboard's core is the same `[]Row` the CLI renders. A custom Svelte table with column selection (the GUI twin of the planned `--fields` flag) and row virtualization avoids a grid dependency and keeps full control over the 8+ columns including the currently-hidden `Reasoning`/`Credits`/`Start`/`LastActivity`.
- **Vite** is the Wails v3 default scaffold and gives HMR during `wails3 dev`.

**How it talks to Go.** `app.go` exposes a bound service whose methods take and return the **already-JSON-tagged DTOs**:
```go
type UsageService struct{}
func (s *UsageService) GetUsage(q core.Query) (core.Result, error) {
    return core.LoadAndAggregate(q, func(stage string) {
        application.Get().EmitEvent("scan:progress", stage)  // Wails v3 event
    })
}
func (s *UsageService) ListSources() []string { return core.AllSources() }
```
Wails v3 codegen produces TS bindings, so the frontend calls `GetUsage(query)` and gets a typed `Result`. `Row` and `Tokens` marshal through their existing JSON tags with **zero DTO duplication**. **Live updates** use Wails **events, not polling**. The Go side runs a watch loop (stdlib `os.Stat` mtime poll on the source dirs, matching the CLI's `--live` approach with no `fsnotify` dependency) and calls `EmitEvent("usage:changed")`. The frontend re-invokes `GetUsage` and diffs into the table. The progress callback streams `scan:progress` to a frontend progress bar. That wires the GUI to the same `core.Progress` seam the CLI uses for its spinner.

**Screen layout (MVP).** Left rail holds source toggles and the date range alongside the view switcher (daily/weekly/monthly/session/summary/blocks). Main holds a uPlot trend chart over the period (cost or total toggle) above the virtualized `Result.Rows` table with column picker and per-model breakdown expansion. Top strip holds `Result.Totals` metric cards (Input/Output/Cache/Total/Cost) reusing the HTML writer's metric concept. An optional detached always-on-top **statusline window** mirrors `llmut statusline`.

---

## Decision 5: Packaging, signing, and CI (fork the release; keep CLI untouched)

**The release pipeline must fork.** Today `release.yml` runs on `ubuntu-latest` only and GoReleaser cross-compiles 5 CGO-free CLI archives. Wails requires **CGO and native webview bindings**. Cross-compilation is impossible, so each OS bundle builds on its own runner. GoReleaser does not produce `.app`/`.dmg`/AppImage/NSIS.

- **Track 1 (unchanged):** existing GoReleaser job, Linux runner, 5 archives + `checksums.txt`. Run with **`GOWORK=off`**. Left as-is so CLI shipping is unaffected.
- **Track 2 (new):** a matrixed `desktop-release.yml` (`ubuntu`/`macos`/`windows-latest`), each running `task build` / `wails3 build`, uploading its bundle to the **same** GitHub Release under a distinct name scheme `llmut-desktop-<os>-<arch>` (no collision with CLI archives). Both are triggered by the `v*` tag.
  - **Linux:** WebKitGTK (`apt-get install libwebkit2gtk-4.1-dev libgtk-3-dev`) produces AppImage + `.deb`.
  - **macOS:** system WebKit produces `.app` (zipped/`.dmg`), built on `macos-latest`.
  - **Windows:** WebView2 (runtime on Win10+/11) produces NSIS `.exe`.

**Signing and notarization (phased):**
- **macOS:** ship the first desktop release **unsigned and un-notarized** with a documented Gatekeeper-bypass note. Signing (Developer ID `codesign` + `notarytool` + staple) is a **follow-up phase** gated on acquiring an Apple Developer account and CI secrets (`APPLE_DEVELOPER_ID`, app-specific password/API key).
- **Windows:** ship **unsigned** initially (SmartScreen warning documented). Authenticode (EV/OV cert) is deferred due to cost and secret management.
- **Linux:** no OS signing required; optionally GPG-sign the `.deb`.

**CI uses two path-filtered workflows so the 95% of PRs that do not touch the GUI stay fast:**
- **`ci.yml` (existing) hardened:** keep the 3-OS stdlib matrix, run with `GOWORK=off`, and **add a zero-dep regression assertion** that fails the build if a dependency sneaks into the root module:
  ```sh
  test ! -s go.sum                          # empty/absent go.sum
  ! grep -q '^require' go.mod                # no require block
  ```
  This makes the zero-dependency selling point a *tested invariant*, not a hope.
- **`desktop-ci.yml` (new), path-filtered to `desktop/**` + `pkg/core/**`:** matrix `ubuntu`/`macos`/`windows`, adds `actions/setup-node@v4` (Vite/TS) + Linux WebKitGTK deps, installs pinned `wails3`, runs `npm ci` in `frontend/` then `task build`, plus `cd desktop && go vet ./... && go test ./...`. Cache npm + Go build cache (Wails builds are slow). Triggered on `pkg/core/**` too, since the desktop app depends on it.

---

## Decision 6: Phased delivery (each phase ships independently)

| Phase | Deliverable | Ships as | New deps in root? | Gate |
|---|---|---|---|---|
| **P0: Core refactor** | Promote data core to `pkg/core`; `LoadAndAggregate`/`Query`/`Result`/`Warning`/`Progress`; `Run`/`runLive` thinned; CI zero-dep assertion added | Normal CLI release `v0.2.0`, fully backward-compatible | **No** | All 7 test files green after each of the 3 migration steps; `--format json` byte-stable |
| **P1: CLI expansion** | Stdlib-only, reuse pure aggregators: `--fields` (unlocks hidden Reasoning/Credits/Start/Last), real `--config` loader (kills the dead no-op), `completion bash\|zsh\|fish`, `--budget`+exit-code, `--by project\|source`, period-`--compare`, `--sparkline` | CLI releases `v0.3.x` | **No** | Each feature independently flagged + tested |
| **P2: Desktop skeleton** | `desktop/go.mod`, gitignored `go.work`, Wails v3 scaffold, `UsageService` over `core.LoadAndAggregate`, Svelte+Vite frontend; `wails3 dev` runs locally | Dev-only; no release | Quarantined in `desktop/` | `wails3 dev` renders real `Result` from workspace core |
| **P3: Desktop MVP** | Trend chart (uPlot) + virtualized table w/ column picker + totals cards + source/view/date controls + live mtime-watch events; `desktop-ci.yml` builds bundle on 3 OSes | Release Track 2 assets, **unsigned**, w/ bypass docs | Quarantined | 3-OS desktop CI green; CLI Track 1 untouched |
| **P4: Polish** | Detached statusline window, budget notifications, `serve` HTTP dashboard on the *same* `LoadAndAggregate`, macOS notarization + Windows Authenticode once certs land | Signed desktop release | Quarantined | Gatekeeper/SmartScreen clean |

**What ships independently.** P0 and P1 are pure CLI releases that never touch Wails and preserve the zero-dep promise. They deliver standalone value (`--fields`, `--config`, budget alerts) even if the desktop app slips. P2-P4 are additive in a quarantined module, so a desktop delay cannot block CLI releases.

---

## Decision 7: Top 5 risks and mitigations

1. **Dependency contamination of the root module.** This is the existential risk because it would break `go install` and violate the project's own CONTRIBUTING contract. **Mitigation:** use a separate module with a gitignored `go.work`, run CI with `GOWORK=off`, and assert `test ! -s go.sum && ! grep -q '^require' go.mod`. Contamination becomes a *red CI build*, not a silent regression.

2. **Wails v3 alpha breaking changes mid-build.** **Mitigation:** pin an exact v3 version (never `@latest`). Blast radius is `desktop/` only (CLI and core tests stay untouched), with a documented ~1-day fallback to v2 because the backend is plain `core` calls behind a thin `app.go`. `desktop-ci.yml` catches breakage on upgrade PRs before merge.

3. **Migration silently changes CLI output and breaks downstream scripts** (`--format json` warnings type change; the `Debug`-gated malformed-file `continue`; the cost-recompute conditions). **Mitigation:** custom `Warning.MarshalJSON` keeps JSON byte-stable; `Result` reuses the old `jsonReport` JSON tags; the tolerant-read flag and cost-pass conditions move **intact**; the existing `report_test`/`parse_test` assertions are the regression net, and the 3-step migration keeps `go test ./...` green at every step.

4. **CI cost/time blowup** (3 OS runners + Node + WebKitGTK + slow Wails compile on every PR). **Mitigation:** path-filter `desktop-ci.yml` to `desktop/**` + `pkg/core/**` so CLI/core-only PRs never pay the desktop cost; cache npm + Go build; leave the fast stdlib `ci.yml` as the default feedback loop.

5. **Unsigned desktop bundles get blocked by Gatekeeper/SmartScreen, tanking first-run trust.** **Mitigation:** ship unsigned **with explicit, documented bypass instructions** in P3; sequence signing/notarization into P4 behind cert/secret acquisition so it doesn't block the MVP; Linux AppImage/`.deb` need no signing and can be the recommended first-class download until macOS/Windows certs land.

---

## Files this plan touches (all absolute)

**Move/rename (data core to `pkg/core`):** `/home/jdziat/Code/jdziat/llm-usage-tracker/internal/usage/{types,parse,paths,pricing,aggregate,jsonutil}.go` and their `_test.go` siblings.
**Rewrite (CLI shell, stays in `internal/usage`):** `/home/jdziat/Code/jdziat/llm-usage-tracker/internal/usage/{cli,report,live,progress}.go`. `parseArgs` emits `(Query, RenderOptions, live)`. `Run` and `runLive` call `core.LoadAndAggregate` plus `Render`, while `progress.go` becomes a callback sink.
**New (desktop module):** `/home/jdziat/Code/jdziat/llm-usage-tracker/desktop/{go.mod,go.sum,main.go,app.go,Taskfile.yml,wails.json,frontend/}`.
**Edit (build/CI/policy):** `/home/jdziat/Code/jdziat/llm-usage-tracker/.gitignore` (+`go.work`, `go.work.sum`, desktop build/node artifacts), `/home/jdziat/Code/jdziat/llm-usage-tracker/.github/workflows/ci.yml` (`GOWORK=off` + zero-dep assertion), new `desktop-ci.yml`, new `desktop-release.yml`; `.goreleaser.yaml` and `release.yml` **untouched**.
**Unchanged (the contract):** `/home/jdziat/Code/jdziat/llm-usage-tracker/go.mod`, `/home/jdziat/Code/jdziat/llm-usage-tracker/cmd/llmut/main.go`.
