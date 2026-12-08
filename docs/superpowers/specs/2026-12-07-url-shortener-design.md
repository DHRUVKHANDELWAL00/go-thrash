# URL Shortener in Go — Design

Date: 2026-12-07

## Intent

A **learning project**. The owner has recently learnt Go and has built CRUD
APIs in Node.js before. The goal is to learn how a professional Go service is
structured and written, not to ship a product. Success means: after finishing,
the owner can start their next Go service from scratch and knows where every
piece goes and *why*.

Because of that, the plan must:

- Introduce each concept in the phase where it solves a problem the learner can
  feel (no "add everything on day one").
- Explain the *why* behind each structural choice, and call out where Go
  differs from Node/Express (errors as values, small interfaces, packages as
  the unit of design, explicit dependency wiring, no framework magic).
- End every phase with something that builds, runs, and is tested.

## Goals

A JSON HTTP API (no frontend) that:

1. **Shortens** a long URL into a short code and **redirects** `GET /{code}` to it.
2. Accepts an optional **custom short code** (alias), rejecting it with a
   conflict error if taken or invalid.
3. Supports an optional **expiry**; expired links stop redirecting.
4. Tracks **click counts** per link without slowing down redirects.
5. Caches redirect lookups in **Redis**.
6. **Rate-limits** link creation.

Professional extras, each introduced in its own phase: Postgres persistence,
migrations, structured logging, env-based config, middleware, graceful
shutdown, unit + integration tests, linting, Makefile, Docker, docker-compose,
CI (GitHub Actions), health checks.

## Non-goals

- User accounts / authentication (explicitly dropped by the owner; possible
  follow-up project).
- A web frontend.
- Production deployment / hosting.
- DDD/CQRS/hexagonal ceremony (see "Prior art").

## Anti-goals (would be a failure even if it works)

- Over-engineered layout copied from `golang-standards/project-layout`
  (`pkg/`, `api/`, `web/`, `build/` … for a ~2k-line service).
- Hiding how things work behind a heavy framework (Gin/Echo/Fiber, an ORM,
  DI containers). The learner should see the plumbing.
- Code that "works" but isn't idiomatic Go (panics for control flow, ignored
  errors, giant interfaces, global state, `utils` packages).
- Phases that leave the project broken or untested.

## Prior art and how it's used

| Source | Take | Skip |
|---|---|---|
| [go.dev: Organizing a Go module](https://go.dev/doc/modules/layout) | `cmd/<name>` for binaries, `internal/` for private packages | — |
| [Ben Johnson: Standard Package Layout](https://medium.com/@benbjohnson/standard-package-layout-7cdbc8391fc1), [benbjohnson/wtf](https://github.com/benbjohnson/wtf) | Domain types + interfaces in one dependency-free package; one package per dependency (`postgres`, `httpapi`, …) | Domain in repo root (we use `internal/shortener` instead, clearer for a learner) |
| [Mat Ryer: HTTP services after 13 years](https://grafana.com/blog/how-i-write-http-services-in-go-after-13-years/) | Tiny `main` calling `run(ctx, args, getenv, stdout…) error`; `routes.go` with all routes; handlers as functions returning `http.Handler` with explicit deps; testing via `run()` | — |
| [Go 1.22 routing enhancements](https://go.dev/blog/routing-enhancements) | Std-lib `http.ServeMux` with method + wildcard patterns; no router library | — |
| [Uber Go style guide](https://github.com/uber-go/guide/blob/master/style.md), [Google Go style guide](https://google.github.io/styleguide/go/) | Reference reading; table-driven tests, error wrapping, naming | — |
| [golang-standards/project-layout](https://github.com/golang-standards/project-layout) | Read as a *counter-example*; it's [not an official standard](https://dev.to/gabrielanhaia/golang-standardsproject-layout-is-not-a-standard-russ-cox-said-so-4kjh) | Almost all of it |
| [ThreeDotsLabs/wild-workouts](https://github.com/ThreeDotsLabs/wild-workouts-go-ddd-example) | Suggested "next read" after finishing | DDD/CQRS for this project |

## Constraints

- Existing repo: `/Users/dhruvkhandelwal/Desktop/go/url-shortner`, contains
  only `go.mod` (`module url_shortner`, `go 1.27.4`). Not yet a git repo.
- Local Go toolchain: go1.27.4 darwin/arm64.
- Docker is assumed available for Postgres/Redis (via docker-compose).

## Architecture (decided)

```
url-shortner/
  cmd/server/main.go       tiny: calls run(), exits non-zero on error
  internal/
    shortener/             domain: Link, errors (ErrNotFound, ErrCodeTaken,
                           ErrExpired, ErrInvalidURL…), Store interface,
                           Service (business rules). Imports no DB/HTTP pkgs.
    memory/                in-memory Store (phase 1; kept for fast tests)
    postgres/              Postgres Store (pgx/v5 + sqlc-generated queries)
    redis/                 caching wrapper implementing shortener.Store
    httpapi/               server.go, routes.go, handlers, middleware, JSON
                           encode/decode helpers, error → status mapping
    config/                load + validate config from env
  migrations/              SQL migrations
  Makefile  Dockerfile  docker-compose.yml  .golangci.yml  .github/workflows/
```

Dependency direction: `httpapi`, `postgres`, `redis`, `memory` → `shortener`.
`shortener` depends on nothing internal. `cmd/server` wires everything.

## Phases (decided order)

0. **Setup** — git init, module, Makefile, golangci-lint, editor setup, README.
1. **Core, no HTTP** — domain types, short-code generation, in-memory store,
   Service, table-driven unit tests.
2. **HTTP API** — std-lib mux, JSON helpers, error → status mapping,
   `httptest` tests.
3. **App skeleton** — `run()` pattern, env config, `log/slog`, middleware
   (request ID, logging, panic recovery), graceful shutdown.
4. **Postgres** — docker-compose, migrations, sqlc + pgx, integration tests.
5. **Features** — custom codes, expiry, click counts (async counting with
   goroutines/channels, flushed in batches; must not block redirects).
6. **Redis cache** in front of redirect lookups.
7. **Rate limiting** with `golang.org/x/time/rate` middleware.
8. **Polish** — multi-stage Dockerfile, GitHub Actions CI (lint, test, build),
   health/readiness endpoints.

Each phase ends with: a short "concepts learned" note, "how this differs from
Node", and links to the relevant section of the reading list.

## API (decided shape; details left to builder)

- `POST /api/links` — body `{ "url", "custom_code"?, "expires_at"? }` → 201 with link
- `GET /api/links/{code}` — link details incl. click count
- `DELETE /api/links/{code}`
- `GET /{code}` — redirect
- `GET /healthz`, `GET /readyz`

## Left to the builder

- Library picks beyond those named (migration tool, config parsing, test
  containers vs. docker-compose for integration tests).
- Short-code algorithm, length, and alphabet.
- Exact JSON field names, error response body shape, redirect status code
  (302 vs 301 — must justify given click counting/expiry).
- Rate-limit keying (per IP is fine) and limits.
- Whether to rename the module path.

## Behaviour calls (Claude's call, owner may override)

- **Duplicate URLs:** shortening the same URL twice creates a new code each
  time (simpler; no dedup lookup).
- **Deleted codes:** a deleted code may be reused.
- **Cache vs. clicks/expiry/delete:** the cache stores the link (incl.
  `expires_at`) with a TTL capped at the link's expiry. Clicks are counted
  at the HTTP/service level on every redirect, so cache hits still count.
  DELETE invalidates the cache entry.
- **Click flush on shutdown:** graceful shutdown drains and flushes pending
  click counts before exit. This doubles as the lesson on shutdown ordering.
- **Rate-limit client IP:** use `r.RemoteAddr` by default. Trusting
  `X-Forwarded-For` is a config flag, off by default, with a note on why.
- **Error introduction:** `ErrNotFound`/`ErrInvalidURL` arrive in phase 1.
  `ErrCodeTaken`/`ErrExpired` arrive in phase 5, together with their HTTP
  mappings and tests.

## Execution note

Confirmed by owner: they **write the code themselves wherever possible**,
following the plan as a guided tutorial. Each step gives the explanation, the
target behaviour, and the tests to make pass. Full code is given only for
boilerplate or genuinely new concepts. Elsewhere the step gives signatures and
hints, with a reference solution in a collapsible section so the owner can
try it first.

## Concurrency as an explicit learning thread

The owner has no deep understanding of concurrency and wants to learn it
here. Concurrency is therefore taught progressively across phases, not left
to phase 5 alone:

- **Phase 1:** `sync.Mutex` / `sync.RWMutex` in the in-memory store.
  **The owner has zero prior understanding of mutexes**, so teach from
  scratch: what a race condition is (with a tiny runnable program that
  loses counter increments), what "mutual exclusion" means (one-key-to-a-
  room analogy), `Lock`/`Unlock` and `defer`, then `RWMutex` (many readers
  or one writer), common mistakes (forgetting to unlock, copying a mutex,
  holding a lock during slow I/O). Verify understanding with a small
  exercise before using it in the store.
- (Phase 1, continued): Why maps aren't safe for
  concurrent use. `go test -race` from day one.
- **Phase 2:** every HTTP request runs in its own goroutine, which is why the
  store had to be safe in phase 1.
- **Phase 3:** `context.Context` (cancellation, deadlines, request scope),
  signal handling, graceful shutdown with `errgroup` or `sync.WaitGroup`.
- **Phase 5 (main lesson):** async click counter. Buffered channel,
  background worker goroutine, `select` with a ticker for batch flushing,
  what to do when the channel is full (drop vs. block — trade-off
  discussed), and clean shutdown/drain. Include an intentional race-bug
  exercise caught by `-race`.
- **Phase 6–7:** cache stampede discussion (`singleflight` as optional
  extra), per-IP limiter map guarded by a mutex with cleanup goroutine.

Each concurrency step includes a short "mental model" explanation with a
diagram, and contrasts it with Node's single-threaded event loop.
