# AGENTS Instructions

## Project

PandaXNG is a Go CLI and MCP server that searches the web and fetches pages
through Lightpanda PandaScript. Search parsers are embedded JS files under
`internal/scripts/`; adblock snapshots are embedded under
`internal/pandaxng/adblock/`.

## Commands

Use Task for builds, checks, and tests:

- `task check` — run `go vet`, `go fmt`, and `go fix`.
- `task test` — run the unit and integration tests on the host with `-race` (depends on `check`).
- `task build` — build the static stripped Linux amd64 binary at `bin/pandaxng`.
- `task e2e` — run the end-to-end suite on the host, including live network checks.
- `task release VERSION=v1.2.3` — build, archive, and publish a GitHub release.
  `VERSION` must be explicitly supplied and non-empty; the Git working tree must
  be clean before building and again after the checks, which may modify files.

`binutils` (`strip`, `objcopy`) is required for `task build`. `task e2e` and
browser-backed integration tests require Lightpanda on `PATH` and skip when it
is missing.

## Browser defaults

CLI `fetch` and MCP `fetch_content` default to `networkalmostidle` with a
10-second timeout per attempt; CLI and MCP `search` default to `domcontentloaded` with a
20-second timeout per engine. Explicit CLI flags override these defaults. For
MCP, request arguments take precedence over server flags, which take precedence
over tool defaults. A failed fetch using a wait mode other than
`domcontentloaded` is retried once with `domcontentloaded`; each attempt has
its own timeout. Cancellation and HTTP error status alone do not trigger a retry.
The overall MCP deadline includes queue time: `timeout + 3s` for search and
`2 × (timeout + 3s)` for fetch, including its possible retry.

Each Lightpanda process has a 32 MiB stdout limit; exceeding it produces an
explicit error, not truncated success. Stderr retains a bounded diagnostic tail.
MCP allows 3 active tool calls and 6 waiting calls; excess calls immediately
return an MCP tool error.

## Conventions

- Layout: `cmd/pandaxng/` wires CLI commands and starts the app; domain logic
  lives in `internal/pandaxng/`, MCP transports/tools in `internal/mcpserver/`,
  and embedded JS parsers in `internal/scripts/`. Keep `main` thin and put real
  work in `run*` functions rather than directly in `RunE`.
- CLI: Cobra with `charm.land/fang/v2` (not legacy `github.com/charmbracelet/fang`).
  `version` and `commit` are `main` string variables injected via `-ldflags` by
  the Taskfile and passed to `fang.WithVersion`/`fang.WithCommit`.
  Shared flags work before or after the subcommand and retain their values.
- Errors: wrap with context using `fmt.Errorf("operation: %w", err)`; return or
  log once, never both. Reports keep per-engine errors instead of failing the
  whole search when another engine succeeds.
- Concurrency: goroutine groups use `golang.org/x/sync/errgroup`; every
  goroutine has a stop path and bounded channels/queues.
- Docs and tests: exported identifiers and packages have doc comments; tests
  live next to code, and CLI contract tests cover help, unknown flags, extra
  arguments, and context cancellation. When flags, tasks, structure, or the
  contract change, update `README.md`, `--help`, and this file in the same
  commit.
- Commits: Conventional Commits, imperative mood, short.
