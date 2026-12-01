# VideoFetch Agent Instructions

Follow [CONTRIBUTING.md](CONTRIBUTING.md) for dependency boundaries, semantic-spacing guidelines, and how to extend the service or browser extension.

## Commands

- Setup: `make setup`
- Format: `make fmt`
- Verify (matches CI): `make verify`
- Build binary: `go build -o videofetch ./cmd/videofetch` or `make build`
- Unit tests: `go test ./cmd/... ./internal/... ./tools/... -race`
- Integration tests: `go test -tags=integration ./internal/integration -v`
- Run: `make run` or `./videofetch --host 0.0.0.0 --port 8080`
- CSS: `bun run build-css`
- Templ/CSS generation: `make generate`
- Browser extension: run commands from `webext/` with Bun (`bun run fmt`, `bun run verify`, `bun run build:chrome`, `bun run lint:firefox`)

## Project Shape

Go 1.23 service with SQLite persistence, a bounded download queue, yt-dlp workers, JSON API, HTMX dashboard, and a React browser extension.

Main paths:

- `cmd/videofetch`: process entrypoint, wiring, entry-point smoke test, and Go dependency-boundary check
- `internal/download`: queue, worker pool, yt-dlp integration, progress/state handling
- `internal/store`: SQLite schema and query helpers
- `internal/server`: API, dashboard, WebSocket, static files, middleware
- `internal/ui`: templ components and generated Go output
- `tools/spacing`: syntax-aware Go and `.templ` semantic-spacing checker/formatter
- `webext`: browser extension source, Biome config, and TS/JSX spacing checker (`webext/scripts/spacing.ts`)

## Conventions

- Keep client-facing error strings stable: `invalid_request`, `invalid_url`, `queue_full`, `invalid_state`, `not_found`, `internal_error`, and existing peers.
- Preserve monotonic progress and bounded queues.
- Pass dependencies explicitly; avoid global mutable state.
- Use JSON tags on API/store structs and keep tunable behavior flag-driven.
- Prefer existing interfaces and helper APIs before adding abstractions.
- Regenerate committed templ output (`make generate`) after editing `.templ` files.
- Run `make fmt` and `make verify` before finishing changes.
