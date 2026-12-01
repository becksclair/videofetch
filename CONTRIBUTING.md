# Contributing to VideoFetch

This guide covers project layout, dependency boundaries, semantic spacing, and the local format and verification loop.

## Setup, Format, and Verify

Install frontend dependencies once from the repository root:

```bash
make setup
```

Format Go, templ, and browser-extension sources (including automatic semantic-spacing fixes):

```bash
make fmt
```

Run the full non-mutating verification suite (the same command `.github/workflows/ci.yml` executes):

```bash
make verify
```

`make verify` checks:

- Go formatting (`gofmt -l`) and Go/templ semantic spacing (`tools/spacing`)
- `go vet ./...` and `go build ./...`
- Go unit, race, entry-point, and dependency-boundary tests (`go test ./cmd/... ./internal/... ./tools/... -race`)
- Tailwind CSS compilation (`bun run build-css`)
- Browser extension checks in `webext/`: Biome formatting, TS/JSX semantic spacing, Biome lint (including React Hooks and import-boundary rules), TypeScript strict typecheck, Bun unit tests, Chrome production build, and Firefox build + `addons-linter`

If you edit `internal/ui/*.templ`, regenerate the committed `internal/ui/*_templ.go` files with `make generate` (install `templ` first with `make tools` if needed).

## Architecture and Dependency Direction

Keep dependencies flowing downward from entrypoints to domain and leaf packages:

- **Go service**
  - `cmd/videofetch`: CLI flags, startup wiring, signal handling, and entry-point smoke tests.
  - `internal/server`: HTTP API, HTMX dashboard handlers, WebSocket stream, static assets, and middleware. May import `internal/download`, `internal/store`, `internal/ui`, and `internal/logging`.
  - `internal/download`: Bounded download queue, worker pool, `yt-dlp` execution, and resume/retry coordination. Must not import `internal/server` or `internal/ui`.
  - `internal/store`: SQLite schema and typed persistence queries. Must not import `internal/server`, `internal/download`, or `internal/ui`.
  - `internal/ui`: Templ dashboard templates and display helpers. May import `internal/download` for view models; must not import `internal/server` or `internal/store`.
  - `internal/config` and `internal/logging`: Leaf packages with no imports from higher `internal/*` packages.
- **Browser extension (`webext/`)**
  - `src/options/` and `src/sidepanel/`: React UI entrypoints that consume `src/lib/` and `src/types.ts`.
  - `src/lib/` and `src/background/`: Shared API client, storage, WebExtension wrappers, and service worker. Must not import `src/options/*` or `src/sidepanel/*`.

Both boundaries are enforced automatically by `make verify` (`TestPackageDependencyBoundaries` in `cmd/videofetch/main_test.go` and `noRestrictedImports` in `webext/biome.json`).

## Adding the Next Behavior

Follow the vertical path of an existing endpoint such as `POST /api/download_single`:

1. **Persistence (`internal/store`)**: If the behavior reads or writes durable state, add a typed query method to `*store.Store` in `internal/store/sqlite.go` and cover it in `internal/store/sqlite_test.go`. Keep SQLite row ownership inside `internal/store`.
2. **Queue or worker logic (`internal/download`)**: If the behavior schedules work or changes download state, add the operation on `*download.Manager` while keeping queue capacity bounded and progress monotonic.
3. **HTTP / dashboard surface (`internal/server`)**: Register the route in `server.New` (`internal/server/server.go`), validate inputs before mutating state, reuse stable client-facing error strings, and test both success and failure responses in `internal/server/server_test.go`.
4. **Configuration or wiring (`internal/config`, `cmd/videofetch`)**: If the behavior introduces a tunable option, add a validated flag field in `internal/config` and wire it in `cmd/videofetch/main.go`.
5. **UI (`internal/ui`, `webext/src`)**: Update `internal/ui/dashboard.templ` (then run `make generate`) or add the matching API helper in `webext/src/lib/api.ts` and UI controls in `webext/src/sidepanel/` or `webext/src/options/`.
6. **Verify**: Run `make fmt` followed by `make verify`.

## Coding Guidelines: Semantic Spacing

Group adjacent lines that serve one purpose, and leave one blank line where the reader moves to a different responsibility. Apply this across Go, `.templ`, TypeScript/TSX, CSS, and configuration.

### Worked Examples

- **Go handler transitions** — see `POST /api/download_single` in [`internal/server/server.go`](internal/server/server.go):
  - Method guard, JSON decode guard, URL validation, duplicate lookup, DB insertion, and the success response are separated by blank lines, while each check's setup (`var req ...` or `st, err := ...`) stays directly attached to its `if`.
- **Server-rendered dashboard markup** — see `Dashboard` and `QueueRows` in [`internal/ui/dashboard.templ`](internal/ui/dashboard.templ):
  - `<h1>` heading, enqueue `<form>`, status feedback `<div>` group, controls `<form>`, and `#queue` results region are separated by blank lines. Inside the controls form, each `<label>` stays attached to its `<select>` control. Adjacent conditional `if` action blocks in `QueueRows` are separated by a blank line.
- **React extension view markup** — see `OptionsApp` in [`webext/src/options/OptionsApp.tsx`](webext/src/options/OptionsApp.tsx):
  - The `<h1>` heading, input groups, action button bar, and conditional `{status ? (...) : null}` feedback region are separated by blank lines, while `<label htmlFor="server-base-url">` and its `<input id="server-base-url" .../>` stay directly together.

### Automated vs. Judgment-Based Boundaries

`make fmt` automatically inserts missing blank lines (and `make verify` rejects their absence) at structural boundaries:

- **Go (`tools/spacing`)**: after closed control-flow blocks (`if`, `for`, `switch`, `select`) followed by another statement in the same block, keeping leading comments attached to the following statement.
- **Templ (`tools/spacing`)**: after heading elements (`<h1>`–`<h6>`), before and after `<form>` and landmark/table elements (`<section>`, `<header>`, `<nav>`, `<main>`, `<aside>`, `<footer>`, `<table>`), and after closed `if`/`for`/`switch` markup blocks when followed by another sibling.
- **TypeScript and JSX (`webext/scripts/spacing.ts`)**: after multi-line control-flow blocks (`if`, `for`, `while`, `do`, `switch`, `try`), after JSX headings, around JSX forms/landmarks/tables, and around multi-line conditional JSX expressions.

Author judgment still governs discretionary transitions that formatters preserve without enforcing:

- Separating test setup, action, and assertion phases when they consist of consecutive single-line statements.
- Separating unrelated groups of declarations or assignments while keeping tightly related lines together (such as `err := ...` with `if err != nil`, consecutive header setters, `<label>` with its control, or consecutive `<option>`/`<th>`/`<td>` items).
- Preserving meaningful whitespace inside string literals, SQL DDL, `<pre>`, `<code>`, `<script>`, and `<textarea>`.
