# llmut Desktop App: Design Vision

> **The one-sentence promise:** *llmut is the flight recorder for your AI coding spend. Open it and know, in five seconds, where every token and dollar went across every agent you run, live.*

The CLI already answers *"what did I spend?"* The desktop app must answer what the CLI structurally **cannot**. *"Where is this going, is it normal, and what is driving it right now?"* That is a spatial and temporal comparison question. Terminals render one table at a time; a window renders a **room of meters that update together.** That is the entire reason this app should exist, and the design must earn it on every screen.

---

## 1. Product positioning

This product is a local-first **observability cockpit for coding-agent cost**, not a "usage viewer." Think `htop`/`Activity Monitor` for AI spend rather than a spreadsheet with a chart bolted on.

Two distinct postures must work simultaneously in the IA:
- **The individual developer** runs Claude Code + Codex + opencode side by side and wants to feel session cost *as it happens* without getting surprised by a cache-heavy refactor.
- **The engineering lead** pays for several seats or projects and needs clear *attribution* to see which project or model is eating the budget and whether this week is an anomaly.

**Positioning pillars (each is a design constraint, not a slogan):**
1. **Local-first and silent.** Zero network, ever. The app reads the same log files the CLI reads (`~/.claude/projects`, `~/.codex/sessions`, `~/.local/share/opencode`, `~/.local/share/amp`, `~/.pi/agent/sessions`) and the discovery-honoring env vars (`CLAUDE_CONFIG_DIR`, `CODEX_HOME`, `OPENCODE_DATA_DIR`, `AMP_DATA_DIR`, `PI_AGENT_DIR`). The UI must *visibly* signal "nothing leaves this machine." That trust differentiator belongs in a small persistent "Offline · Local files only" pill in the title bar, not buried in an About box.
2. **Multi-agent native.** Every competitor (ccusage) is single-tool. llmut already unifies five sources behind one `Source` field. The desktop's hero capability is a **side-by-side, same-axis comparison of all five agents**. No CLI table conveys that well.
3. **Live by default.** The `blocks` view already models Claude's 5-hour billing windows with an `--active` notion of "the window you're in right now." The desktop makes that window a **living gauge**, not a row you re-run a command to refresh.
4. **Same engine, no drift.** The backend calls the exact `LoadAndAggregate(Query)` core the CLI uses, so a number in the GUI is byte-identical to the same number in `llmut`. We never reimplement aggregation in JavaScript. The frontend stays a *view* over `Result.Rows`, and all math stays in Go.

We explicitly refuse to build a generic SaaS dashboard or a telemetry uploader. The aesthetic target is *instrument panel*, not *marketing site*.

---

## 2. The primary user job

> *"I run AI coding agents all day. Tell me where the money goes (by time, by model, by project, by session) and warn me before a window gets expensive. Make the answer trustworthy enough that I'd quote it to my finance team."*

Decomposed into the four sub-jobs the IA is built around:
- **Orient:** "Is today/this week normal?" Maps to Overview.
- **Attribute:** "What is the cost *made of*?" (model mix plus cache vs. fresh and reasoning tokens). Maps to Breakdown.
- **Investigate over time:** "When did it spike, and is the trend up?" Maps to Trends.
- **Drill to the cause:** "Which project or session, and which 5-hour window?" Maps to Drill-down + Live.

Everything else (settings and exports) is in service of these four.

---

## 3. Information architecture & navigation

**Shell:** A persistent **left rail** (icon + label, ~200px, collapsible to 56px icons). Because this is a desktop app, we use the chrome a window affords rather than cramming tabs. The rail is the primary nav and never scrolls away.

```
┌────────────────────────────────────────────────────────────────┐
│  llmut          [ Offline · Local ]      ◷ Last scan 0:02 ago   │  ← title bar
├──────────┬─────────────────────────────────────────────────────┤
│ ◉ Overview│                                                     │
│ ◫ Models  │            ACTIVE VIEW CANVAS                       │
│ ∿ Trends  │                                                     │
│ ⊞ Projects│   ┌─ Global filter bar (sticky, top of canvas) ─┐  │
│ ▸ Sessions│   │ Range ▾  Sources ▾  Project ▾  Model ▾  ⟳   │  │
│ ◐ Live    │   └──────────────────────────────────────────────┘  │
│ ──────────│                                                     │
│ ⚙ Sources │                                                     │
│ ⚙ Settings│                                                     │
└──────────┴─────────────────────────────────────────────────────┘
```

**Two global, always-present elements** (the spine of the product):

1. **The Filter Bar** (sticky under the title bar, on every data screen). One set of controls drives *every* view, mapping 1:1 onto the `Query` struct so the GUI and CLI share semantics:
   - **Range:** segmented control `Today · 7d · 30d · This Month · Custom…` maps to `Since`/`Until`. Custom opens a dual-month date picker. (CLI parity: `--since/--until`.)
   - **Sources:** a multi-select chip group with the five agents, each with its own glyph + signature color (see §6). De-selecting excludes that source from the loaded set (`Query.Sources`). All five are lit by default.
   - **Project:** typeahead over discovered project names (`Query.Project` substring filter), with a "× All projects" reset.
   - **Model:** multi-select of normalized model families seen in range (drives a client-side row filter over `ModelBreakdowns`).
   - **Group-by toggle:** `Combined ⇄ Per-project` (`Query.Instances`).
   - **⟳ Refresh / Live toggle:** manual rescan, plus an auto-refresh switch (the data-side `Progress` callback emits scan stages so the spinner is real, not faked).
   - Filters are **URL-state-like and persistent** across views. Switch from Overview to Trends and your range and source/project filters carry over. This is the single biggest ergonomic win over re-typing flags.

2. **The Time-scale selector** lives *inside* the filter bar context for time-bucketed screens. The `Day · Week · Month` segmented control maps to `Query.View` (`daily`/`weekly`/`monthly`) and only appears on Overview and Trends.

**Why a rail + global filter bar instead of tabs everywhere.** The user's mental model is "one dataset, many lenses." The filter bar *is* the dataset selector; the rail *is* the lens selector. They're orthogonal, so they get orthogonal controls. This is a structural advantage the CLI can't offer. In the CLI, changing the lens means re-running with different positionals and re-typing all the flags.

---

## 4. The screens

### 4.1 Overview: *"Is today normal?"*

The landing screen targets **five-second orientation**, laid out top to bottom.

- **Hero stat strip (4 "instrument" cards), full-width row.** Each card is a number with a sparkline-sized context behind it:
  1. **Spend (range):** big mono number, e.g. `$42.18`, with a faint Δ vs. the previous equal-length period (`▲ 12% vs prior 7d`) in the accent-amber/teal of up/down.
  2. **Total tokens:** `38.2M`, with the **cache-read ratio** as a thin stacked bar beneath it. Cache reads are cheap, so a high ratio is a good-news signal worth surfacing (currently invisible in the CLI's human views).
  3. **Active models:** count plus the top model's name (`6 models · opus-4-8 leads`).
  4. **Live window:** if a Claude 5-hour `blocks` window is currently open, this card becomes a **mini live gauge**. A radial ring fills toward `--session-length` alongside time remaining (`3h 12m left`) and spend-so-far. If no window is open, it reads "No active window." This is the only card that animates on its own.

- **The "Spend by day" hero chart** (≈55% of remaining height). A **bar-per-bucket column chart** (day/week/month per the time-scale selector), where each bar is **stacked by source color** so you read both the *total height* (how much) and the *composition* (which agents) at a glance. Hovering a bar pops an inspector with the exact `Tokens` and `CostUSD` for that bucket; clicking a bar deep-links into Trends focused on that bucket. A dashed horizontal **budget line** overlays if a budget is set (see §5 settings parity).

- **Two compact panels side-by-side below it:**
  - **Top models (right):** the `summary` view, top 5 by cost, as horizontal bars with cost labels. "See all" jumps to Models.
  - **Top projects (left):** same, keyed on project. (This realizes the `--by project` rollup the CLI roadmap wants, but visual.)

The hero strip and live ring update on the same scan tick. A successful rescan flashes a 1-line "Updated · 0.3s · 1,204 events" toast that fades so you trust freshness without noise.

### 4.2 Models: *"What is the cost made of?"*

The attribution screen is keyed on model. It surfaces the **hidden data the CLI computes but hides**: `Reasoning` tokens and `Credits` alongside the cache-creation vs. cache-read split.

- **Left 40%: model leaderboard.** Each model card-row displays the normalized family name (`claude-opus-4-8`) with its source glyph and mono total cost alongside a **token-composition micro-bar** (a single horizontal bar segmented into Input / Output / Cache-Create / Cache-Read / Reasoning, each in its own hue from the §6 data-viz palette). Sorted by cost desc (`sortedSummaryRows`). Clicking selects it.

- **Right 60%: the selected model's anatomy.**
  - A **donut of token categories** (the five token kinds) with absolute counts and the dollar contribution of each. It makes vivid that cache-read can be 60% of tokens while representing only 4% of cost. This is the single most *educational* view in the product and it is pure presentation over data already in `Tokens`.
  - A **"fast vs. standard" callout** for models that carry a fast multiplier (opus-4-8 = 2×, 4-7/4-6 = 6×). If the user's effective `Speed` is `fast`, show "You're on fast tier (this model costs 2× standard)" with the standard-tier counterfactual cost. This turns the invisible `fastMultiplier` logic into an actionable insight. No competitor surfaces this.
  - A **price provenance line:** "$5.00 / $25.00 per 1M in/out · offline table, verified 2026-06-09." It reinforces the trust pillar and explains `$0` rows directly (`Unknown model: counted at $0`).

### 4.3 Trends: *"When did it spike, is it climbing?"*

This temporal screen delivers the marquee **comparison** workflow that the CLI cannot do well.

- **Multi-series area/line chart** over the range, with one line per source (toggle to per-model or per-project via a small selector). The Y-axis switches between **Cost · Total tokens · Reasoning tokens**. Curves use stepped or straight segments rather than interpolation that misrepresents discrete buckets.
- **Compare mode.** A toggle overlays the **previous equal-length period as a ghost line** (dashed, 40% opacity) with a delta legend. This makes the `--compare previous` roadmap feature spatial so you *see* the climb without computing it.
- **Brushing.** Drag across the chart to set the range and write back into the global `Since/Until`. Selecting a span updates every card and reveals a "Selected: May 3–9 · $18.40 · ▲22%" summary bar.
- **Anomaly ticks.** Buckets more than ~2σ above the trailing mean get a small amber caret; hovering explains "3.1× your daily median." Cheap to compute over `Result.Rows`, high perceived intelligence.

### 4.4 Projects: *"Which project is eating the budget?"*

A **treemap** serves as the hero. Each rectangle is a project whose area is proportional to cost and whose color marks the dominant source. Big rectangles highlight your expensive repos at a glance, because a treemap answers "where's the money" faster than any sorted list. Click a rectangle to drill into that project's session list (4.5) pre-filtered. Below the treemap, a sortable table fallback (cost / tokens / sessions / last active) serves the keyboard-driven user who wants precise numbers and column sort.

### 4.5 Sessions (drill-down): *"Which session, exactly?"*

This deepest lens surfaces `Row.Start`/`Row.LastActivity` plus `SessionID` and `Project`. The engine computes all four today while the CLI's table and pretty views hide them.

- **A virtualized list/table of sessions** (handles tens of thousands of rows) with columns for project · source glyph · **duration** (`LastActivity − Start`, rendered as a thin horizontal "duration bar" positioned on a shared timeline so you literally *see* when sessions overlapped) · models-used chips · tokens · cost.
- **Clicking a row opens a detail drawer** from the right. It shows the session's full model breakdown donut and token composition. It also includes the time span and raw event count alongside the source path on disk (with a "Reveal in Finder/Files" desktop-only button). This is the "open the black box" moment.
- Sort/filter inherits the global bar; a per-screen search box filters by `SessionID`/project substring (CLI parity: `--id`, `--project`).

### 4.6 Live: *"What's happening right now?"*

The screen that justifies a *window* over a *command*. It is the `blocks --active --live` experience, redesigned as a cockpit:

- **The big gauge:** a large radial progress ring for the current Claude 5-hour window tracks elapsed/`SessionLength` and real-time countdown alongside accumulated spend and projected end-of-window spend (linear extrapolation, clearly labeled "projected"). If `--token-limit` is set, a second arc shows percent-of-limit, turning amber at 80% and red at 100% (parity with the statusline `%`).
- **A live event ticker** down the right side streams the most recent events as the file watcher detects appended lines (`14:32 · opus-4-8 · +12.4k tok · +$0.06`). This heartbeat makes the app feel *alive* in a way no periodic full-rescan ever could.
- **Per-source live tiles** across the bottom show one small tile per active agent with its last-minute token rate, so a user running Claude + Codex concurrently sees both pulses at once.
- Live updates ride file-watch (append detection) for the ticker, with a full `LoadAndAggregate` rescan on a slower cadence for totals. The `Progress` callback drives a subtle scan-pulse on the refresh control so the user knows it's working, never a frozen screen.

### 4.7 Sources: *"Where is my data coming from?"*

A configuration *and* diagnostics screen, because in a local-first tool the #1 support question is "why don't I see my Codex usage?"

- **Five source rows.** Each row shows the agent glyph + name with a **green/amber/grey status dot** (found & readable / found but empty / not found). It also lists the **resolved path(s)** on disk with event count and data date span. This makes the otherwise-silent path discovery (`defaultSourcePaths`, the env-var overrides) *visible and debuggable*.
- Each row has an **"Override path…"** picker (native desktop folder dialog) writing into `Query.SourcePaths`, and a "Use env var (`CODEX_HOME`)" hint showing what would be auto-detected.
- A **Codex speed detector** indicator shows whether `config.toml` resolved to fast/standard tier (the `detectCodexSpeed` logic), with a manual override so users can inspect and change a hidden setting that affects every Codex cost number.

### 4.8 Settings: preferences & parity

Maps to the data/presentation split cleanly. Sections:
- **Defaults:** default range/view plus timezone (`Query.Location`) and start-of-week (monday/sunday) alongside cost mode (auto/calculate/display) and Codex speed. These are the data-concern config fields and match what a future `~/.config/llmut/config.toml` holds, so the GUI becomes the *editor* for that file and keeps CLI and GUI in sync.
- **Budgets & alerts:** set a USD budget per period (day/week/month) and an optional token limit; these power the budget line in Overview and the Live gauge thresholds, and (desktop-only) fire a **native OS notification** when a live window crosses a threshold.
- **Appearance:** theme (System / Dark / Light / "Phosphor" high-contrast) and density (Comfortable / Compact) plus number format.
- **Export:** one-click export of the *current filtered view* to CSV / JSON / HTML / a print-ready PDF, reusing the existing writers' field set (including the Reasoning/Credits columns the CSV already emits). A "Copy as CLI command" button regenerates the exact `llmut …` invocation that reproduces the current screen. It bridges power users back to the terminal and doubles as a teaching tool.

---

## 5. Signature interactions

1. **Linked filtering, everywhere.** One filter bar drives all screens; changing range/source/project animates a coordinated update across every visible chart (cross-filtering, like a real BI cockpit). The mental model is *steering one dataset through different lenses*, never *re-running a query.*
2. **Hover-to-inspect, click-to-drill.** Every bar or ring segment and every treemap tile or table row has a hover inspector (exact tokens + cost). Clicking **deep-links into the next screen pre-filtered**. An Overview bar opens a Trends bucket; a Projects tile opens a Sessions list; a session row opens its drawer. The whole app is one continuous drill path. This *is* the GUI's reason to exist; a CLI cannot link views.
3. **The live pulse.** A single shared scan tick updates the hero strip together with the live ring and event ticker, flashing a sub-second "Updated" indicator. The Live screen's event ticker and countdown make idle-watching useful, so the app earns a permanent spot on a second monitor.
4. **Compare-as-a-gesture.** Brushing a span on Trends, or flipping Compare-to-previous, turns the hardest analytical question ("is this normal?") into a drag and a glance.
5. **Keyboard-first power layer.** `⌘K` command palette to jump views / set range / pick a project; number keys 1–6 switch lenses; `/` focuses the filter search. It respects the developer audience and never forces the mouse.
6. **Honest motion.** Animation is functional only: 200ms number tweens on data change plus the live ring's continuous sweep and a gentle refresh pulse. **No decorative parallax, no gradient shimmer.** Motion communicates state change; nothing moves for delight alone.

---

## 6. Visual direction: instrument panel

The current HTML export literally ships `font-family: Inter` on a `#f7f8fa` slate-and-blue card grid. That is precisely the generic look to **reject.** The desktop app's identity is **"oscilloscope meets terminal."** It uses a calm, dark, data-dense surface where the *data is the only thing that glows.*

**Default theme: Dark ("Graphite"), with a distinctive amber/teal signal language.**

| Role | Hex | Use |
|---|---|---|
| Canvas base | `#0E1116` | app background (near-black, slightly warm graphite, neither pure black nor blue-black) |
| Surface | `#171B22` | cards, rails, panels |
| Surface raised | `#1F242D` | hovered rows, drawers, popovers |
| Hairline | `#2A3039` | 1px borders, gridlines, separators |
| Text primary | `#E6E1D6` | warm off-white (paper, not clinical white) setting the "phosphor on graphite" tone |
| Text muted | `#8B94A3` | labels, axes, secondary |
| **Signal Amber** | `#F2A33C` | brand accent: spend, primary KPIs, the live ring, "up/expensive" |
| **Signal Teal** | `#3FB6A8` | counter-accent: savings, "down/good", cache-read efficiency |
| Alert Red | `#E5484D` | over-budget, errors, anomaly carets |
| Caution | `#E3B341` | approaching-limit, warnings |

**Source identity colors** (each agent owns a hue so stacked bars and tiles are instantly legible):

| Source | Hex | Glyph |
|---|---|---|
| claude | `#D97757` (terracotta) | ◆ |
| codex | `#10A37F` (codex green) | ▲ |
| opencode | `#6E9FEC` (steel blue) | ● |
| amp | `#C77DFF` (violet) | ✦ |
| pi | `#E8C547` (gold) | ▸ |

**Token-category data-viz palette** (the five token kinds in composition bars/donuts, sequential, distinguishable on dark, colorblind-considered):

| Category | Hex |
|---|---|
| Input | `#5AA9E6` |
| Output | `#3FB6A8` |
| Cache-create | `#9B8AFB` |
| Cache-read | `#4C5A6E` (deliberately dim because it is cheap and visually background) |
| Reasoning | `#F2A33C` |

**Typography (no Inter, no system-default-as-personality):**
- **Display / numerals:** **Berkeley Mono** (or **IBM Plex Mono** as the open fallback) for *every number* (costs and token counts plus dates). Monospaced figures align in columns automatically and read as "instrument readout." This single choice is most of the app's character.
- **UI text / labels:** **Söhne** or, as an open-source-safe default, **Geist** *(not* Inter*)*. It is a grotesque with a slightly mechanical bone structure that pairs with the mono numerals without fighting them.
- **Headings:** the same UI face, tightened tracking, sentence case. No marketing-bold.
- Tabular figures and `font-variant-numeric: tabular-nums` enforced on all data.

**Data-viz house style:**
- **Flat, sharp, gridded.** Thin 1px hairline gridlines (`#2A3039`) frame every chart. Elements omit drop shadows and glossy fills and keep square bar caps. Area fills sit at ~12–18% opacity over a 1px stroke. The aesthetic reference is a **scope trace / spec sheet**, not a Dribbble dashboard.
- **One accent does the talking.** A chart is mostly muted greys; the *current* metric glows amber. Composition uses the source or token palettes. We never rainbow-vomit.
- **Density: Comfortable default, Compact available.** Compact targets the power user who wants ccusage-table information density with GUI legibility. It tightens row heights and numeral sizes to fit more rows per screen.
- **Light theme ("Paper"):** a warm `#F7F4EC` canvas with `#1A1D23` ink and the same amber/teal signals, suited for screenshots and bright rooms. Dark is the hero; light is a first-class equal, not an afterthought.
- **Rounding:** 6px radii on cards, 4px on chips/buttons. It is soft enough to feel modern and hard enough to feel like tooling, without pill-everything styling.

The net feeling is flipping on a **bench instrument**. Surfaces stay dark and precise with crisp mono numbers. One warm amber glow tracks what matters while each agent keeps its own color. Distinctly *not* another Inter-and-purple SaaS panel.

---

## 7. Empty, loading & error states

These are where local-first tools usually fail the user; we treat them as primary screens.

- **First-run / no sources found.** Not a sad shrug. A **"Sources" diagnostic checklist** sits front and center. It lists the five agents with their expected default paths and env-vars plus a live ✓/✗ disk probe. "We looked in `~/.codex/sessions` (not found). Point us at it" launches a folder picker. The empty state *teaches the path model* and gets the user to data in one click. It reads as a calm pre-flight check rather than an error.
- **Sources found but range empty.** Show "No usage in this range" alongside a one-tap chip for the nearest range with data ("Jump to last 30 days"). Never show a blank canvas.
- **Scanning / loading.** The `Progress` callback drives a **real, staged** indicator ("Scanning Claude · 412 files…"), not a fake spinner. Skeleton shells for cards and charts use hairline-outlined placeholders that match final layout so nothing jumps. First paint of cached totals appears immediately and refines as the scan completes without blocking the screen.
- **Partial failure (a source errors).** The CLI swallows per-source read errors into warnings (surfaced only under `--debug`). The desktop **never hides them**. A non-blocking amber banner ("Couldn't read 3 Codex files; showing the rest. Details") expands to the `Warning{Source, Message}` list. The other four sources render fully. Degraded, never broken.
- **Unknown model ($0 cost).** Rows with models absent from the offline price table render the cost cell in muted text with an `ⓘ Unknown model: tokens counted, cost unpriced` tooltip and a one-line footer tally ("2 models unpriced, 1.2M tokens"). Honest about the limit instead of silently showing $0.
- **Stale data / watcher lost.** If file-watching drops, the freshness clock in the title bar turns amber ("Last scan 6m ago · paused") with a one-tap resume. The user always knows whether what they're looking at is live.

---

## 8. How the desktop exceeds the CLI

Every item below is *impossible or miserable* in a terminal, and most run on data the engine **already computes today**.

1. **Coordinated, multi-panel state.** The CLI shows one table per invocation. The desktop shows spend + composition + trend + live window **at once, cross-filtered.** Orientation drops from "run four commands and hold them in your head" to "one glance."
2. **Drill-through navigation.** Click a day to see its sessions, then open a session's anatomy. The CLI has no concept of "click this number to see what's inside it." This is the core GUI dividend.
3. **The hidden data, finally visible.** `Reasoning` tokens and `Credits` join the cache-create vs. cache-read split. `Start`/`LastActivity` durations and the fast-tier multiplier appear alongside them. The engine computes all of these today while the CLI's human-readable views omit them. The desktop's Models and Sessions screens surface them with zero new aggregation.
4. **Real liveness.** A continuously sweeping 5-hour-window gauge runs beside a streaming event ticker and OS-native budget notifications. `--live` clears and re-prints a table on a timer; the desktop *pulses.*
5. **Spatial comparison.** Treemaps show project attribution. Ghost lines overlay prior periods while anomaly ticks answer "is this normal?" by shape rather than arithmetic.
6. **Native OS integration.** Folder pickers for source paths and "Reveal in Finder/Files" on session logs sit alongside native budget notifications and an optional menu-bar/tray live readout. None of these exist for a CLI.
7. **Config as a first-class surface.** The Settings screen *edits the shared config file*, so adjusting defaults in the GUI changes the CLI's behavior too. The GUI becomes the friendly front door to the same engine, not a parallel universe.
8. **Trust artifacts for the engineering lead.** Print-ready PDF/HTML export of the current filtered view includes price-provenance footers and the "verified on" date so you can drop it straight into a budget review. The CLI exports raw CSV; the desktop exports a *defensible report.*

The desktop keeps the **same numbers and engine with the same offline-and-silent guarantee**. It rearranges a sequence of tables into a room of live, linked instruments. That rearrangement is the product.

---

### Phased delivery (design-led sequence)
1. **Phase 1 (Read & orient):** Shell + filter bar + **Overview** + **Models**, dark "Graphite" theme, static `LoadAndAggregate` over the range. Ships the core orientation + attribution jobs and surfaces the hidden token/reasoning data immediately.
2. **Phase 2 (Time & drill):** **Trends** (with compare-to-previous + brushing) and **Projects-to-Sessions** drill-through with the session detail drawer. Delivers the comparison and investigation jobs the CLI can't.
3. **Phase 3 (Live):** **Live** cockpit (radial window gauge + event ticker + per-source tiles) on file-watch, plus **Sources** diagnostics and native budget notifications. Delivers the "feels alive" promise and the local-first trust surface.
4. **Phase 4 (Polish & parity):** **Settings** as the shared-config editor, light "Paper" theme, Compact density, exports (PDF/HTML/CSV/JSON), command palette + "Copy as CLI command." Closes the loop between GUI and CLI.

**Relevant grounding files:** `/home/jdziat/Code/jdziat/llm-usage-tracker/internal/usage/types.go` (the `Tokens`/`Row`/`Event` DTOs the frontend renders, incl. the hidden `Reasoning`/`Credits`/`Start`/`LastActivity` fields), `/home/jdziat/Code/jdziat/llm-usage-tracker/internal/usage/aggregate.go` (the seven view aggregators the screens map onto), `/home/jdziat/Code/jdziat/llm-usage-tracker/internal/usage/pricing.go` (offline price table + fast multipliers the Models screen visualizes), `/home/jdziat/Code/jdziat/llm-usage-tracker/internal/usage/paths.go` (source discovery the Sources screen exposes), `/home/jdziat/Code/jdziat/llm-usage-tracker/internal/usage/report.go` (existing writers/field set the exports reuse, plus the `Inter`+slate HTML the dark theme deliberately rejects).
