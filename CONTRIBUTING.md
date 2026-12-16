# Contributing to neokapi

This document covers contributor setup and repository conventions. See
[`web/docs/contribute/`](web/docs/contribute/) for architecture and guides to
extending the engine.

## Repository layout

The Go modules share a [workspace](go.work). Use the module that owns the
operation. The last column lists other modules in this repository that may
supply packages, including transitive imports.

| Change | Module | May use |
| --- | --- | --- |
| Parse content, resolve context or implement a reusable check | [Framework](go.mod) | No other module in this repository |
| Apply the check to a project or sync its context | [Host](host/go.mod) | Framework |
| Parse flags and present a result | [CLI](cli/go.mod) | Framework, host |
| Assemble the `kapi` command tree | [kapi](kapi/go.mod) | Framework, host, CLI |
| Show the result in the desktop app | [kapi-desktop](apps/kapi-desktop/go.mod) | Framework, host |
| Define platform store and event interfaces | [Bowrain Core](bowrain/core/go.mod) | Framework |
| Add a command to `kapi-bowrain` | [Bowrain plugin](bowrain/plugin/go.mod) | Framework, host, CLI |
| Authorize a request or run a job on the server | [Bowrain](bowrain/go.mod) | Framework, host, Bowrain Core |

For example, a rule for matching a term belongs in the framework. Both a
checkout and the server can apply it. The shared operation that checks a file
belongs in `host/` so desktop callers can use it without Cobra. Permission to
approve a change in a shared project belongs to the server.

The plugin runs as a separate process. Put shared wire types in
[`core/venue`](core/venue/) and client operations in
[`host/venue`](host/venue/). The [server contract](web/docs/contribute/architecture/server/the-server-venue.md)
distinguishes plugin commands from the context sync client built into kapi.

`make check-module-boundaries` checks the Go imports in the table. It also
checks the [pnpm workspace](pnpm-workspace.yaml) for imports from Apache
packages into AGPL code. See [the module decision](web/docs/contribute/architecture/foundations/framework-and-modules.md)
for the isolation checks and the modules under `plugins/`.

## Prerequisites

Beyond a Go toolchain and Node, the build needs **ICU development libraries**:
the SQLite FTS5 ICU tokenizer is compiled through cgo, so content memory and
terms do not build without them.

```bash
brew bundle                                    # macOS — see Brewfile
sudo apt-get install libicu-dev pkg-config     # Debian / Ubuntu
make doctor                                    # report what is still missing
```

`make doctor` is read-only: it checks Go, pkg-config, ICU (through pkg-config,
the same way the cgo build looks for it), Node and `vp`, and reports the install
command for anything absent. Run it first if a build fails in a way that does
not name a cause.

## Building and testing

```bash
make build       # Build the kapi CLI -> bin/kapi
make test        # Run all tests (framework + bowrain)
make check       # fmt + vet + lint
make check-gofmt # Guard: every tracked .go file is gofmt-clean (CI gates on this)
make pre-push    # Run the checks relevant to your changes (mirrors CI)
```

**Use `make`, not a bare `go test ./...`.** The Makefile passes `-tags fts5`
and puts Homebrew's ICU on `PKG_CONFIG_PATH`; without those, `go` fails with
`no such function: fts5` at runtime, or a bare `[build failed]` that never
mentions ICU. `make help` is the catalog of targets.

Run a single test with `go test -tags fts5 ./core/flow/ -run TestName -v`. For
the frontend packages, use `vp` (viteplus) rather than `npx` — e.g.
`vp check --fix` before committing.

Some suites need a PostgreSQL. They skip themselves when neither Docker nor
`BOWRAIN_TEST_POSTGRES_URL` is available, so they are never a blocker locally;
with Docker running, `make test-integration` exercises the cross-store
(SQLite/Postgres) parity lane.

Build and audit targets use default paths for sibling repositories and
reference checkouts. To use a different directory layout, see
[`docs/internals/workspace-paths.md`](docs/internals/workspace-paths.md).
That guide also explains failures from `make check-abs-paths`.

### Formatting: `make fmt` is a fixer, `make check-gofmt` is the check

`make fmt` runs `gofmt -w -s` over the tree. It **rewrites files and exits 0**,
so use `make check-gofmt` (`scripts/check-gofmt.sh`) to detect formatting drift.
That check runs in the *Repo guards* CI job and through `make lint` and
`make pre-push`.

Review comment changes after formatting. `gofmt` interprets `''` and double
backticks in doc comments as TeX quotation marks and replaces them with curly
quotes. This can corrupt a description of an empty SQL string while leaving
valid Go source.

Write such literals as `an empty string` or `""`. If `make check-gofmt` warns
about these quote sequences in a comment, reword the comment before formatting.

## Go conventions

Use functional options (`New(required, ...Option)`) for public framework APIs
under `core/`, `memory/`, `terms/` and `providers/`. This keeps external callers
source-compatible as optional settings are added.

Internal application services in `host/`, `cli/` and `bowrain/` may use a config
struct (`New(Config)`) when constructors and callers evolve together in the
repository.

Write exported Go comments for the caller. Document who closes a returned
resource, how long a borrowed value stays valid, and what can have changed when
an operation returns an error. In an implementation, explain the constraint
behind a surprising choice. A regression test can carry the example that
would break if the constraint were removed.

## Pull requests

- Keep changes focused; one logical change per PR.
- Use clear, conventional commit messages.
- Make sure `make pre-push` and CI are green.
- Add or update tests alongside behavioural changes (table-driven tests are the
  norm; format changes use read -> write -> compare roundtrips).
- Follow the writing and brand conventions in
  [`docs/internals/brand-communication.md`](docs/internals/brand-communication.md)
  for any user-facing prose.

## Licensing of contributions

The nearest `LICENSE` file governs a contribution. The framework, CLI and
shared frontend use [Apache-2.0](LICENSE). The Bowrain platform uses
[AGPL-3.0](bowrain/LICENSE). Its [CLI plugin](bowrain/plugin/LICENSE) and
[mobile client](bowrain/mobile/LICENSE) use Apache-2.0.
