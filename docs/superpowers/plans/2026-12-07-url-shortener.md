# URL Shortener Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.
>
> **For the owner (primary reader):** you write the code. Each task gives you
> the *why*, the tests, the exact names/signatures, and hints. Reference
> solutions are hidden in `<details>` blocks — try first, peek second.

**Goal:** A professional-quality Go JSON API that shortens URLs, built by hand as a guided tour of how real Go services are structured.

**Architecture:** A dependency-free domain package (`internal/shortener`) holds types, errors, the `Store` interface and business rules. Each external concern (memory, Postgres, Redis, HTTP) gets its own package that depends *on* the domain, never the other way round. `cmd/server/main.go` is tiny and calls `run()`, which wires everything explicitly.

**Tech Stack:** Go 1.27 std-lib (`net/http` ServeMux, `log/slog`, `context`, `sync`, `testing`), pgx/v5 + sqlc, goose (migrations), go-redis/v9, `golang.org/x/time/rate`, `golang.org/x/sync/errgroup`, golangci-lint v2, Docker / docker-compose, GitHub Actions.

**Spec:** `docs/superpowers/specs/2026-12-07-url-shortener-design.md`

## Global Constraints

- Module path stays `url_shortner`; Go directive `go 1.27.4`. Imports look like `url_shortner/internal/shortener`.
- No web framework, no ORM, no DI container. Router is `http.ServeMux`.
- `internal/shortener` imports only the standard library.
- Every phase ends green: `make test` (which runs `go test -race ./...`) and `make lint` pass before committing.
- Never ignore an error. Wrap with context: `fmt.Errorf("get link %q: %w", code, err)`.
- No package-level mutable state (no global DB, logger, or config).
- No auth, no frontend.

## Review Focus

1. **Custom code that shadows a route** (`api`, `healthz`, `readyz`) → must be rejected with 400, not silently unreachable. *Test in Task 5.1.*
2. **Hostile or malformed URLs** (`javascript:alert(1)`, `ftp://x`, `/relative`, `http://` with no host, > 2048 chars) → 400; we must never redirect to a non-http(s) scheme. *Test in Task 1.3.*
3. **Bad request bodies** (empty, invalid JSON, unknown fields, > 1 MiB) → 400 with a JSON error, never 500. *Test in Task 2.2.*
4. **Click counter under pressure** (buffer full, or shutdown with clicks pending) → redirects never block; pending clicks are flushed on shutdown. *Tests in Task 5.3.*
5. **Redis unavailable** → redirects still work from Postgres (cache fails open). *Test in Task 6.1.*

## File Map

```
cmd/server/main.go            main() + run() — wiring only
internal/config/config.go     Config struct, Load(getenv)
internal/shortener/
  link.go                     Link, errors, Store, ClickRecorder interfaces
  code.go                     NewCode, ValidateCustomCode
  validate.go                 ValidateURL
  service.go                  Service (business rules)
  storetest/storetest.go      shared contract tests for any Store
internal/memory/store.go      in-memory Store (mutex lesson)
internal/postgres/            store.go, queries.sql, sqlc-generated db/
internal/redis/cache.go       CachedStore wrapping another Store
internal/clicks/counter.go    async click counter (channels lesson)
internal/httpapi/
  server.go  routes.go  handlers.go  json.go  errors.go
  middleware.go  ratelimit.go
migrations/00001_create_links.sql
learn/race/main.go            throwaway race-condition demo (Task 1.1)
Makefile  Dockerfile  docker-compose.yml  .golangci.yml  sqlc.yaml
.github/workflows/ci.yml
```

### Reading list (read alongside, not before)

- [Organizing a Go module](https://go.dev/doc/modules/layout), the official layout guide
- [Ben Johnson, Standard Package Layout](https://medium.com/@benbjohnson/standard-package-layout-7cdbc8391fc1), the layout this plan uses
- [Mat Ryer, HTTP services after 13 years](https://grafana.com/blog/how-i-write-http-services-in-go-after-13-years/), the source of `run()`, `routes.go` and the encode/decode helpers
- [Go 1.22 routing](https://go.dev/blog/routing-enhancements)
- [Uber style guide](https://github.com/uber-go/guide/blob/master/style.md) and [Google style guide](https://google.github.io/styleguide/go/)
- [Go memory model](https://go.dev/ref/mem): skim it after Phase 1 and again after Phase 5

---

## Phase 0 — Setup

### Task 0.1: Repo, tooling, and a server that starts

**Concepts:** modules, `cmd/` vs `internal/`, why a Makefile, what a linter catches that the compiler doesn't.
**Node contrast:** `go.mod` ≈ `package.json`, but there's no `node_modules`: dependencies go into a shared module cache. `go.sum` ≈ lockfile. No `npm start`, so `make run` fills that role.

**Files:**
- Create: `.gitignore`, `Makefile`, `.golangci.yml`, `README.md`, `cmd/server/main.go`
- Keep: `go.mod`

- [ ] **Step 1:** `git init`. Add a `.gitignore` containing `/bin/`, `.env`, `*.out`, `.DS_Store`.
- [ ] **Step 2:** Install golangci-lint: `brew install golangci-lint`. Check it with `golangci-lint --version` (expect v2.x).
- [ ] **Step 3:** Create `.golangci.yml`:

```yaml
version: "2"
linters:
  enable: [errcheck, govet, staticcheck, unused, ineffassign, revive, gosec, bodyclose, contextcheck, errorlint]
formatters:
  enable: [gofmt, goimports]
```

- [ ] **Step 4:** Create the `Makefile` with these targets: `run` (`go run ./cmd/server`), `build` (`go build -o bin/server ./cmd/server`), `test` (`go test -race ./...`), `lint` (`golangci-lint run`), `fmt` (`golangci-lint fmt`). Add more targets later, as phases need them.
- [ ] **Step 5:** Write `cmd/server/main.go` so it prints `url shortener starting` and exits.
- [ ] **Step 6:** Run `make run && make lint && make test`. Expected output: the message, no lint issues, and `no test files`.
- [ ] **Step 7:** Write a `README.md` with one paragraph and the make targets. Commit: `chore: project skeleton, Makefile, linter`.

---

## Phase 1 — Core domain, no HTTP

### Task 1.1: Understand race conditions and mutexes (no project code)

This task is all learning. **Do not skip it.** Everything concurrent later in the plan builds on it.

**The mental model:**

- **Node:** one thread runs your JS. Two callbacks *never* run at the same moment, so `count++` is always safe. Concurrency in Node means *taking turns*.
- **Go:** goroutines really run **at the same time** on multiple CPU cores. `count++` is three steps: *read* count, *add 1*, *write* it back. Two goroutines can both read `5` and both write `6`, which loses one increment. That's a **race condition**.
- A **mutex** (*mut*ual *ex*clusion) works like the only key to a small room. `mu.Lock()` takes the key; if someone else has it, you **wait**. `mu.Unlock()` hands it back. Code between Lock and Unlock (the *critical section*) runs for one goroutine at a time.

```
goroutine A: Lock ── read 5 ── write 6 ── Unlock
goroutine B:   Lock (waits......................) ── read 6 ── write 7 ── Unlock
```

- **`sync.RWMutex`:** many goroutines may *read* together (`RLock`/`RUnlock`), but a *writer* (`Lock`) gets the room alone. Use it when reads far outnumber writes, as with redirects.
- **Go maps are not safe** for concurrent writes, and a concurrent read+write can crash the program with `fatal error: concurrent map writes`.
- **The race detector:** `go test -race` / `go run -race` watches memory accesses and reports unsynchronised ones. Use it always.

**Common mistakes:** forgetting `Unlock` (everyone waits forever, a *deadlock*). Hence the idiom `mu.Lock(); defer mu.Unlock()`. Copying a struct that contains a mutex (`go vet` catches this, so pass pointers). Holding a lock while doing slow I/O, which makes everyone wait behind a network call.

**Files:** Create `learn/race/main.go` (throwaway; delete in Task 1.4 or keep it as notes).

- [ ] **Step 1:** Write a program that starts 1000 goroutines. Each does `counter++` once. Use a `sync.WaitGroup` to wait for them all, then print `counter`.
- [ ] **Step 2:** Run it several times with `go run ./learn/race`. Expected: a number **below 1000** on some runs. Run `go run -race ./learn/race`. Expected: a `WARNING: DATA RACE` report.
- [ ] **Step 3:** Fix it with a `sync.Mutex`. Run with `-race` again. Expected: always `1000`, no warning.
- [ ] **Step 4:** Change the program to write into a `map[int]int` from 1000 goroutines *without* a lock, and observe the crash. Then fix it with the mutex.
- [ ] **Step 5 (self-check):** answer these in your own words in `learn/race/NOTES.md`. (1) Why is `counter++` not safe? (2) What does `defer mu.Unlock()` protect you from? (3) When would you choose `RWMutex` over `Mutex`?

<details><summary>Reference solution (Step 3)</summary>

```go
package main

import (
	"fmt"
	"sync"
)

func main() {
	var (
		mu      sync.Mutex
		wg      sync.WaitGroup
		counter int
	)
	for range 1000 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			mu.Lock()
			defer mu.Unlock()
			counter++
		}()
	}
	wg.Wait()
	fmt.Println(counter)
}
```
</details>

- [ ] **Step 6:** Commit: `learn: race condition and mutex demo`.

### Task 1.2: Domain types, errors, and short-code generation

**Concepts:** errors are *values* (sentinel errors plus `errors.Is`); small interfaces defined by the *consumer*; `crypto/rand`; table-driven tests.
**Node contrast:** no `throw`/`try`. Functions return `(value, error)` and you check the error right away. Interfaces are satisfied *implicitly*, with no `implements` keyword.

**Files:**
- Create: `internal/shortener/link.go`, `internal/shortener/code.go`, `internal/shortener/code_test.go`

**Interfaces (Produces):**

```go
// link.go
type Link struct {
	Code      string
	URL       string
	CreatedAt time.Time
	ExpiresAt *time.Time // nil = never expires
	Clicks    int64
}

var (
	ErrNotFound   = errors.New("link not found")
	ErrInvalidURL = errors.New("invalid url")
	ErrCodeTaken  = errors.New("short code already taken") // store-level collision; HTTP mapping arrives in Phase 5
)

type Store interface {
	Create(ctx context.Context, l Link) error            // ErrCodeTaken if code exists
	Get(ctx context.Context, code string) (Link, error)  // ErrNotFound
	Delete(ctx context.Context, code string) error       // ErrNotFound
}

// code.go
const codeLength = 7
const codeAlphabet = "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789"
func NewCode() (string, error)
```

> *Deviation from spec, minor:* `ErrCodeTaken` appears here because random codes can collide and the service must retry. Custom-code conflicts and their HTTP 409 still arrive in Phase 5.

- [ ] **Step 1: Write the failing test** `TestNewCode` in `code_test.go`. It generates 1000 codes and asserts that each has length 7, uses only characters from `codeAlphabet`, and that all are unique (use a `map[string]bool`).
- [ ] **Step 2:** Run `go test ./internal/shortener/`. Expected: FAIL, `undefined: NewCode`.
- [ ] **Step 3:** Implement `link.go` (types above) and `NewCode`. Hint: use `crypto/rand.Int(rand.Reader, big.NewInt(len(alphabet)))` for each character, or read random bytes and reject any byte ≥ 248 (= 62×4) to avoid modulo bias. Why `crypto/rand`: `math/rand` codes are guessable.
- [ ] **Step 4:** Run `make test`. Expected: PASS.
- [ ] **Step 5:** Commit: `feat(shortener): domain types and code generation`.

### Task 1.3: URL validation

**Files:** Create `internal/shortener/validate.go`, `internal/shortener/validate_test.go`

**Produces:** `func ValidateURL(raw string) error` returns an error wrapping `ErrInvalidURL`, or nil.

- [ ] **Step 1: Write the failing table-driven test** `TestValidateURL`:

```go
tests := []struct {
	name    string
	in      string
	wantErr bool
}{
	{"https ok", "https://go.dev/doc", false},
	{"http ok", "http://example.com", false},
	{"with query", "https://a.com/x?y=1#z", false},
	{"empty", "", true},
	{"relative", "/foo", true},
	{"no host", "http://", true},
	{"ftp scheme", "ftp://example.com", true},
	{"javascript", "javascript:alert(1)", true},
	{"spaces", "https://exa mple.com", true},
	{"too long", "https://a.com/" + strings.Repeat("a", 2048), true},
}
// for each: err := ValidateURL(tt.in); check (err != nil) == tt.wantErr
// and, when wantErr, errors.Is(err, ErrInvalidURL)
```

- [ ] **Step 2:** Run it. Expected: FAIL.
- [ ] **Step 3:** Implement. Hint: `len(raw) > 2048` → error; `url.ParseRequestURI`; scheme must be `http` or `https`; `u.Host != ""`. Wrap with `fmt.Errorf("%w: %s", ErrInvalidURL, reason)`.
- [ ] **Step 4:** Run. Expected: PASS. Commit: `feat(shortener): url validation`.

### Task 1.4: Store contract tests and the in-memory store (mutex in practice)

**Concepts:** one test suite that *any* `Store` must pass (you'll reuse it for Postgres and Redis); `RWMutex` protecting a map; returning copies, not pointers into the map.
**Why a mutex here:** in Phase 2 every HTTP request runs in its own goroutine, so this map *will* be accessed concurrently.

**Files:**
- Create: `internal/shortener/storetest/storetest.go`, `internal/memory/store.go`, `internal/memory/store_test.go`
- Delete (optional): `learn/race/`

**Produces:**

```go
// storetest
func Run(t *testing.T, newStore func(t *testing.T) shortener.Store)

// memory
type Store struct { mu sync.RWMutex; links map[string]shortener.Link }
func New() *Store
// + Create, Get, Delete satisfying shortener.Store
```

- [ ] **Step 1: Write the contract tests** in `storetest.Run`, each as a `t.Run` subtest:
  - `create then get`: Create a Link with `Code:"abc1234"`, then Get it. The fields equal what was stored (compare times with `.Equal`).
  - `get missing`: `errors.Is(err, shortener.ErrNotFound)`.
  - `duplicate code`: a second Create with the same code gives `errors.Is(err, shortener.ErrCodeTaken)`.
  - `delete`: Delete, then Get gives ErrNotFound.
  - `delete missing`: ErrNotFound.
  - `concurrent access`: 50 goroutines each Create a unique code and then Get it. Wait with a WaitGroup. No errors. (This test exists for `-race`.)
- [ ] **Step 2:** `memory/store_test.go`: `func TestStore(t *testing.T) { storetest.Run(t, func(*testing.T) shortener.Store { return memory.New() }) }`. Run it. Expected: FAIL (`undefined: memory.New`).
- [ ] **Step 3:** Implement `memory.Store`. Writers use `Lock`, `Get` uses `RLock`. Always `defer` the unlock.
- [ ] **Step 4:** Run `make test` (it includes `-race`). Expected: PASS. Then **remove the locking temporarily** and run it again. Expected: a race report or a crash. Put the locking back. This step proves to you that the mutex matters.

<details><summary>Reference: Get</summary>

```go
func (s *Store) Get(_ context.Context, code string) (shortener.Link, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	l, ok := s.links[code]
	if !ok {
		return shortener.Link{}, shortener.ErrNotFound
	}
	return l, nil // a copy: callers can't mutate our map's value
}
```
</details>

- [ ] **Step 5:** Commit: `feat(memory): in-memory store with contract tests`.

### Task 1.5: The Service

**Concepts:** business rules live in one place; inject time and randomness so tests are deterministic; accept interfaces, return structs.
**Node contrast:** there's no DI container, so you pass dependencies through the constructor yourself.

**Files:** Create `internal/shortener/service.go`, `internal/shortener/service_test.go` (package `shortener`, an internal test, so it can set unexported fields).

**Produces:**

```go
type CreateInput struct {
	URL        string
	CustomCode string     // used from Phase 5
	ExpiresAt  *time.Time // used from Phase 5
}

type Service struct {
	store   Store
	now     func() time.Time
	newCode func() (string, error)
}

func NewService(store Store) *Service // now=time.Now, newCode=NewCode
func (s *Service) Create(ctx context.Context, in CreateInput) (Link, error)
func (s *Service) Get(ctx context.Context, code string) (Link, error)     // details
func (s *Service) Resolve(ctx context.Context, code string) (Link, error) // for redirects; gains expiry + clicks in Phase 5
func (s *Service) Delete(ctx context.Context, code string) error
```

- [ ] **Step 1: Write the failing tests** using a **hand-written fake store** defined in the test file. (You can't use `memory.New()` here: `memory` imports `shortener`, so a test inside package `shortener` importing `memory` would be an import cycle. Fakes are idiomatic Go, so no mocking library is needed.)
  - `TestCreate_InvalidURL`: `errors.Is(err, ErrInvalidURL)`.
  - `TestCreate_SetsFields`: set `now` to fixed `2026-01-02T03:04:05Z` and `newCode` to return `"abc1234"`. The result has that code, the URL, and that CreatedAt.
  - `TestCreate_RetriesOnCollision`: the fake store returns `ErrCodeTaken` twice, then succeeds. `newCode` is called 3 times and Create succeeds.
  - `TestCreate_GivesUpAfter3Collisions`: the store always returns `ErrCodeTaken`. The error wraps `ErrCodeTaken`.
- [ ] **Step 2:** Run. Expected: FAIL.
- [ ] **Step 3:** Implement. Retry up to 3 attempts. `Get`, `Resolve` and `Delete` delegate to the store for now.
- [ ] **Step 4:** `make test lint`. Expected: PASS. Commit: `feat(shortener): service with create/get/resolve/delete`.

---

## Phase 2 — HTTP API

**Concurrency note:** `http.Server` runs **each request in its own goroutine**. That's why Task 1.4 needed the mutex. In Node, the event loop gives you this safety for free.

### Task 2.1: JSON helpers and error mapping

**Concepts:** generics for `encode[T]`/`decode[T]` (Ryer's pattern); `errors.Is` to map domain errors to HTTP statuses in **one** place.

**Files:** Create `internal/httpapi/json.go`, `internal/httpapi/errors.go`, `internal/httpapi/json_test.go`

**Produces:**

```go
func encode[T any](w http.ResponseWriter, status int, v T) error
func decode[T any](r *http.Request) (T, error) // 1 MiB limit, DisallowUnknownFields, rejects trailing data
type errorResponse struct { Error string `json:"error"` }
func writeError(w http.ResponseWriter, logger *slog.Logger, err error)
// mapping: ErrInvalidURL/decode errors→400, ErrNotFound→404, anything else→500 with body "internal error" (log the real error)
```

- [ ] **Step 1:** Write `TestDecode`. Valid JSON decodes. `""`, `"{"`, `{"nope":1}` (unknown field), `{"url":"x"}{"url":"y"}` (trailing data), and a 2 MiB body all return errors.
- [ ] **Step 2:** Write `TestWriteError`. A table of error → status. A wrapped error (`fmt.Errorf("x: %w", shortener.ErrNotFound)`) still gives 404. An unknown error gives 500 and the body doesn't leak the error text.
- [ ] **Step 3:** Run, see it FAIL. Implement. Hint: `http.MaxBytesReader(nil, r.Body, 1<<20)`; `dec.DisallowUnknownFields()`; after `Decode`, `dec.More()` or a second `Decode` returning `io.EOF` detects trailing data. Wrap decode errors in a `badRequestError` type so `writeError` can map them to 400 with `errors.As`.
- [ ] **Step 4:** PASS. Commit: `feat(httpapi): json helpers and error mapping`.

### Task 2.2: Handlers and routes

**Concepts:** handlers are functions that *return* `http.Handler` and close over their dependencies; all routes in one file; `httptest`.
**Node contrast:** `mux.Handle("GET /{code}", h)` ≈ `app.get('/:code', h)`; `r.PathValue("code")` ≈ `req.params.code`.

**Files:** Create `internal/httpapi/server.go`, `routes.go`, `handlers.go`, `handlers_test.go`

**Produces:**

```go
// server.go
func NewHandler(logger *slog.Logger, svc *shortener.Service, baseURL string) http.Handler
// routes.go
func addRoutes(mux *http.ServeMux, logger *slog.Logger, svc *shortener.Service, baseURL string)
//   POST   /api/links         → handleCreateLink   201
//   GET    /api/links/{code}  → handleGetLink      200
//   DELETE /api/links/{code}  → handleDeleteLink   204
//   GET    /{code}            → handleRedirect     302
//   GET    /healthz           → handleHealthz      200 {"status":"ok"}
// handlers.go
type createLinkRequest struct {
	URL        string     `json:"url"`
	CustomCode string     `json:"custom_code,omitempty"`
	ExpiresAt  *time.Time `json:"expires_at,omitempty"`
}
type linkResponse struct {
	Code      string     `json:"code"`
	ShortURL  string     `json:"short_url"` // baseURL + "/" + code
	URL       string     `json:"url"`
	CreatedAt time.Time  `json:"created_at"`
	ExpiresAt *time.Time `json:"expires_at,omitempty"`
	Clicks    int64      `json:"clicks"`
}
```

**Why 302, not 301:** browsers cache a 301 permanently, so repeat visits never reach us. Clicks would go uncounted and expiry and deletion would be ignored.

- [ ] **Step 1: Write the failing tests** with `httptest.NewRecorder` against `NewHandler(slog.New(slog.DiscardHandler), shortener.NewService(memory.New()), "http://sho.rt")`. (`httpapi_test` is an external test package, so importing `memory` is fine.)
  - `POST /api/links {"url":"https://go.dev"}` gives 201, a JSON body with a 7-char `code`, and `short_url == "http://sho.rt/"+code`.
  - `POST` with `{"url":"javascript:alert(1)"}` gives 400 with `{"error":...}`.
  - `POST` with an empty body / `{"bad":1}` gives 400 (Review Focus #3).
  - Create, then `GET /{code}` gives 302 with `Location` equal to the original URL.
  - `GET /zzzzzzz` gives 404.
  - Create, `GET /api/links/{code}` gives 200 with matching fields.
  - Create, `DELETE`, then `GET /{code}` gives 404. `DELETE` on a missing code gives 404.
  - `PUT /api/links` gives 405 (ServeMux does this for free).
  - `GET /healthz` gives 200.
- [ ] **Step 2:** Run, see it FAIL. Implement.
- [ ] **Step 3:** PASS. Commit: `feat(httpapi): handlers and routes`.

---

## Phase 3 — Application skeleton

### Task 3.1: Config from environment

**Files:** Create `internal/config/config.go`, `config_test.go`

**Produces:**

```go
type Config struct {
	Addr               string        // ADDR, default ":8080"
	BaseURL            string        // BASE_URL, default "http://localhost:8080"
	DatabaseURL        string        // DATABASE_URL, empty → in-memory store
	RedisURL           string        // REDIS_URL, empty → no cache
	LogLevel           slog.Level    // LOG_LEVEL debug|info|warn|error, default info
	ShutdownTimeout    time.Duration // SHUTDOWN_TIMEOUT, default 10s
	RateLimitRPS       float64       // RATE_LIMIT_RPS, default 1
	RateLimitBurst     int           // RATE_LIMIT_BURST, default 5
	TrustProxy         bool          // TRUST_PROXY, default false
	ClickFlushInterval time.Duration // CLICK_FLUSH_INTERVAL, default 5s
	ClickBufferSize    int           // CLICK_BUFFER_SIZE, default 10000
	CacheTTL           time.Duration // CACHE_TTL, default 1m
}
func Load(getenv func(string) string) (Config, error)
```

Why `getenv` as a parameter: tests pass a fake function and never touch real env vars, so the tests can run in parallel safely.

- [ ] **Step 1:** Tests. Empty env gives all defaults. Each var overrides its field. `SHUTDOWN_TIMEOUT=abc`, `RATE_LIMIT_BURST=-1` and `LOG_LEVEL=loud` each return an error that names the variable. Use `errors.Join` to report *all* bad vars at once.
- [ ] **Step 2:** FAIL → implement with `strconv` / `time.ParseDuration` / `level.UnmarshalText` → PASS. Commit: `feat(config): load from env`.

### Task 3.2: Middleware — request ID, logging, panic recovery

**Concepts:** middleware is just `func(http.Handler) http.Handler`; `context.WithValue` with an unexported key type; wrapping `ResponseWriter` to capture the status; structured logs with `slog`.
**Node contrast:** the same idea as Express `app.use`, but explicit composition instead of `next()`.

**Files:** Create `internal/httpapi/middleware.go`, `middleware_test.go`. Modify `server.go` to wrap the mux: `recoverer(requestID(logRequests(mux)))`.

**Produces:**

```go
func requestID(next http.Handler) http.Handler                     // reuse incoming X-Request-ID or generate 16 hex chars; set on response + ctx
func requestIDFrom(ctx context.Context) string
func logRequests(logger *slog.Logger) func(http.Handler) http.Handler // logs method, path, status, duration, request_id
func recoverer(logger *slog.Logger) func(http.Handler) http.Handler  // panic → log stack, 500 JSON
```

- [ ] **Step 1:** Tests. The response has an `X-Request-ID` header. An incoming header is preserved. A handler that panics gives a 500 and the test doesn't crash. The logging middleware, given a logger writing to a `bytes.Buffer` via `slog.NewJSONHandler`, logs `"status":404` for a 404.
- [ ] **Step 2:** FAIL → implement → PASS. Commit: `feat(httpapi): request id, logging, recovery middleware`.

### Task 3.3: `run()`, context, and graceful shutdown

**Concepts (concurrency part 2):**
- **`context.Context`** is a cancellation signal passed down the call chain. When the user hits Ctrl-C, one `cancel()` tells every goroutine "stop now". Every function that does I/O takes `ctx` as its first argument.
- **Graceful shutdown:** stop accepting new connections, let in-flight requests finish (up to a timeout), then exit.
- **`errgroup`:** start several goroutines; if any fails, cancel the rest; `Wait()` returns the first error.

**Node contrast:** ≈ `process.on('SIGTERM', () => server.close())`, but here cancellation flows through `ctx` to every piece of the app.

**Files:** Modify `cmd/server/main.go`. Create `cmd/server/main_test.go`. Add `make tidy` (`go mod tidy`). Run `go get golang.org/x/sync/errgroup`.

**Produces:**

```go
func run(ctx context.Context, args []string, getenv func(string) string, stdout, stderr io.Writer) error
```

`main` does only this: `ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)`, then `if err := run(...); err != nil { fmt.Fprintln(os.Stderr, err); os.Exit(1) }`.

- [ ] **Step 1: Test** `TestRun`. Find a free port: `net.Listen("tcp", "127.0.0.1:0")`, read the `Addr()`, then close the listener. Start `run` in a goroutine with a fake `getenv` returning that `ADDR`. Poll `GET /healthz` until it returns 200 (timeout 5s). Cancel the ctx. `run` returns `nil` within the shutdown timeout.
- [ ] **Step 2:** Implement. In an errgroup, goroutine 1 runs `srv.ListenAndServe()` and ignores `http.ErrServerClosed`. Goroutine 2 does `<-ctx.Done()`, then `srv.Shutdown(shutdownCtx)` with a fresh `context.WithTimeout(context.Background(), cfg.ShutdownTimeout)`. **Why a fresh context:** the original is already cancelled.
- [ ] **Step 3:** Run it manually: `make run`, curl a POST and a redirect, press Ctrl-C, and see a `shutdown complete` log. Commit: `feat: run() with graceful shutdown`.

<details><summary>Reference: run() core</summary>

```go
g, gctx := errgroup.WithContext(ctx)
g.Go(func() error {
	logger.Info("listening", "addr", srv.Addr)
	if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
		return fmt.Errorf("listen: %w", err)
	}
	return nil
})
g.Go(func() error {
	<-gctx.Done()
	shutdownCtx, cancel := context.WithTimeout(context.Background(), cfg.ShutdownTimeout)
	defer cancel()
	return srv.Shutdown(shutdownCtx)
})
return g.Wait()
```
</details>

---

## Phase 4 — Postgres

### Task 4.1: docker-compose, migrations, sqlc

**Concepts:** SQL first, then code generation (sqlc) instead of an ORM; Go 1.24+ `tool` directives so everyone runs the same sqlc/goose versions; migrations as versioned files.
**Node contrast:** like Prisma/Knex migrations, but you write the SQL and sqlc writes type-safe Go for it.

**Files:** Create `docker-compose.yml` (postgres:17, redis:7), `migrations/00001_create_links.sql`, `sqlc.yaml`, `internal/postgres/queries.sql`; generated `internal/postgres/db/*`. Makefile: add `db-up` (`docker compose up -d`), `db-down`, `migrate-up`, `migrate-down` (`go tool goose -dir migrations postgres "$$DATABASE_URL" up`), `sqlc` (`go tool sqlc generate`).

- [ ] **Step 1:** `go get -tool github.com/sqlc-dev/sqlc/cmd/sqlc@latest` and `go get -tool github.com/pressly/goose/v3/cmd/goose@latest`.
- [ ] **Step 2:** Write the migration:

```sql
-- +goose Up
CREATE TABLE links (
    code        TEXT PRIMARY KEY,
    url         TEXT NOT NULL,
    created_at  TIMESTAMPTZ NOT NULL DEFAULT now(),
    expires_at  TIMESTAMPTZ,
    clicks      BIGINT NOT NULL DEFAULT 0
);
-- +goose Down
DROP TABLE links;
```

- [ ] **Step 3:** Write queries: `CreateLink :exec`, `GetLink :one`, `DeleteLink :execrows`, `AddClicks :exec` (`UPDATE links SET clicks = clicks + $2 WHERE code = $1`). Configure `sqlc.yaml` with engine postgresql, `sql_package: pgx/v5`, out `internal/postgres/db`.
- [ ] **Step 4:** `make db-up migrate-up sqlc`. Expected: the generated files exist and `go build ./...` passes. Commit generated code too. **Why:** builds shouldn't depend on running a generator.

### Task 4.2: Postgres Store

**Files:** Create `internal/postgres/store.go`, `store_test.go`

**Produces:** `func New(pool *pgxpool.Pool) *Store`, plus the `shortener.Store` methods.

- [ ] **Step 1:** Test: `storetest.Run(t, ...)`. The factory reads `TEST_DATABASE_URL` and calls `t.Skip` when it's unset. It opens a pool and runs `TRUNCATE links` before each subtest. Add `make test-integration` (`TEST_DATABASE_URL=postgres://... go test -race -count=1 ./internal/postgres/...`).
- [ ] **Step 2:** Implement. Map `pgx.ErrNoRows` → `ErrNotFound`. Map `*pgconn.PgError` with `Code == "23505"` (unique violation) → `ErrCodeTaken` using `errors.As`. `DeleteLink` returning 0 rows → `ErrNotFound`. Convert `pgtype.Timestamptz` ↔ `*time.Time` in small helper functions.
- [ ] **Step 3:** `make test-integration`. Expected: the same contract tests that pass for memory now pass for Postgres. **This is the payoff of the interface.**
- [ ] **Step 4:** Wire into `run()`. If `cfg.DatabaseURL != ""`, use `pgxpool.New(ctx, url)`, `pool.Ping`, `defer pool.Close()`, and `postgres.New(pool)`. Otherwise use `memory.New()`. Commit: `feat(postgres): store backed by pgx + sqlc`.

---

## Phase 5 — Features

### Task 5.1: Custom short codes

**Files:** Modify `internal/shortener/code.go`, `link.go`, `service.go`, tests; `internal/httpapi/errors.go`, `handlers_test.go`.

**Produces:**

```go
var ErrInvalidCode = errors.New("invalid short code")
var reservedCodes = map[string]bool{"api": true, "healthz": true, "readyz": true}
func ValidateCustomCode(code string) error // ^[A-Za-z0-9_-]{3,32}$ and not reserved (case-insensitive) → else wraps ErrInvalidCode
```

The error mapping gains `ErrInvalidCode` → 400 and `ErrCodeTaken` → 409.

- [ ] **Step 1:** Tests. `ValidateCustomCode` table: `"my-link"` ok, `"ab"` too short, a 33-char code too long, `"has space"`, `"emoji🙂"`, `"api"`, `"HEALTHZ"` (Review Focus #1). Service: a custom code is used as-is with **no retry** on `ErrCodeTaken` (that error goes to the caller). HTTP: a duplicate custom code gives 409, `custom_code:"api"` gives 400.
- [ ] **Step 2:** FAIL → implement → PASS. Commit: `feat: custom short codes`.

### Task 5.2: Expiry

**Produces:** `var ErrExpired = errors.New("link expired")`, mapped to **410 Gone**, and `var ErrInvalidExpiry = errors.New("expiry must be in the future")`, mapped to **400**. `Create` rejects an `ExpiresAt` that isn't after `now()` with `ErrInvalidExpiry`. `Resolve` returns `ErrExpired` when `ExpiresAt != nil && !now().Before(*ExpiresAt)`. `Get` (details) still returns expired links, so the owner can see them.

- [ ] **Step 1:** Tests with an injected `now`: an expiry in the past at create gives 400; a link expiring at T resolves at T-1s; at T exactly it gives ErrExpired; at T+1s it gives ErrExpired. HTTP: `GET /{code}` on an expired link gives 410; `GET /api/links/{code}` gives 200.
- [ ] **Step 2:** FAIL → implement → PASS. Commit: `feat: link expiry`.

### Task 5.3: Async click counter (main concurrency lesson)

**The mental model:**
- **Problem:** writing `UPDATE ... clicks+1` to the database on every redirect makes redirects slow, and hot links hammer one row.
- **Idea:** the redirect handler drops the code into a **channel** (a thread-safe queue) and returns at once. **One** background goroutine (the *worker*) reads from the channel, adds up the counts in a map, and every N seconds writes them to the store in one batch.
- **Channel:** `ch := make(chan string, 10000)` is a buffered pipe. `ch <- code` sends; `code := <-ch` receives. *Only the worker touches the map*, so **no mutex is needed**. This is Go's motto: *"Don't communicate by sharing memory; share memory by communicating."* Compare with Task 1.4, where several goroutines touched the map, so a mutex was required.
- **`select`:** wait on several channels at once, and whichever is ready first wins:

```
for {
  select {
  case code := <-ch:      counts[code]++
  case <-ticker.C:        flush(counts)
  case <-ctx.Done():      drain ch, final flush, return
  }
}
```

- **Full buffer:** a send on a full channel *blocks*, which would stall redirects. Use `select { case ch <- code: default: dropped.Add(1) }`. That's a **non-blocking send**: under extreme load we drop a click instead of slowing users. That's a trade-off: counts become approximate under overload. Log the drop count.
- **`atomic.Int64`:** a counter many goroutines can increment safely without a mutex. It's the right tool for a single number.

**Files:** Create `internal/clicks/counter.go`, `counter_test.go`. Modify `shortener/link.go` (add the interface), `service.go`, `memory/store.go`, `postgres/store.go`, `storetest`, `cmd/server/main.go`.

**Interfaces (Produces):**

```go
// shortener/link.go
type ClickRecorder interface{ Record(code string) }
// Store gains:
AddClicks(ctx context.Context, counts map[string]int64) error // unknown codes ignored

// shortener/service.go
func NewService(store Store, opts ...Option) *Service
func WithClickRecorder(r ClickRecorder) Option // default: no-op recorder
// Resolve now calls s.clicks.Record(code) after a successful, non-expired lookup.

// clicks/counter.go
type Flusher interface {
	AddClicks(ctx context.Context, counts map[string]int64) error
}
type Counter struct { /* ch chan string; flusher Flusher; interval time.Duration; logger *slog.Logger; dropped atomic.Int64 */ }
func New(f Flusher, bufferSize int, interval time.Duration, logger *slog.Logger) *Counter
func (c *Counter) Record(code string)            // never blocks
func (c *Counter) Run(ctx context.Context) error // until ctx done, then drain + final flush with a fresh 5s context
func (c *Counter) Dropped() int64
```

- [ ] **Step 1: Contract test** in storetest: `add clicks`. Create a link, `AddClicks({code:3})` twice, then Get gives `Clicks == 6`. An unknown code gives no error.
- [ ] **Step 2: Counter tests** with a fake flusher that records calls under a mutex. (Yes, the *test* needs one: the worker goroutine and the test goroutine both read the fake's state.)
  - `TestCounter_FlushesOnTick`: interval 10ms. Record "a" 3× and "b" 1×. Wait until the flusher has received totals `a:3, b:1` (poll with a 1s deadline).
  - `TestCounter_FlushesOnShutdown`: interval 1h. Record 5×, cancel ctx, `Run` returns, and the flusher got `a:5` (Review Focus #4).
  - `TestCounter_NeverBlocks`: buffer size 1, `Run` *not* started. Record 1000× and it returns quickly; `Dropped() == 999` (Review Focus #4).
  - `TestCounter_FlushError`: the flusher returns an error. The counter logs it and keeps running (no panic, no exit). Counts are retained for the next flush.
- [ ] **Step 3:** FAIL → implement → `make test` PASS (with `-race`).
- [ ] **Step 4: Race-bug exercise.** Temporarily add a method `Pending() int` that reads `len(c.counts)` from the test goroutine, and call it from a test while `Run` is going. Run `go test -race ./internal/clicks/`. Expected: `DATA RACE`. Explain in `NOTES.md` *why*: two goroutines, one map, no lock or channel between them. Delete the method.
- [ ] **Step 5: Wire and order the shutdown** in `run()`. The HTTP server must stop **first**, so no new `Record` calls arrive. *Then* cancel the counter, so it drains and flushes. Use a separate `counterCtx, cancelCounter := context.WithCancel(context.Background())`, run `counter.Run(counterCtx)` in its own goroutine, and after `srv.Shutdown` returns call `cancelCounter()` and wait for `Run` to return.

<details><summary>Reference: Run</summary>

```go
func (c *Counter) Run(ctx context.Context) error {
	counts := make(map[string]int64)
	ticker := time.NewTicker(c.interval)
	defer ticker.Stop()

	flush := func(fctx context.Context) {
		if len(counts) == 0 {
			return
		}
		if err := c.flusher.AddClicks(fctx, counts); err != nil {
			c.logger.Error("flush clicks", "err", err, "codes", len(counts))
			return // keep counts; retry next tick
		}
		counts = make(map[string]int64)
	}

	for {
		select {
		case code := <-c.ch:
			counts[code]++
		case <-ticker.C:
			flush(ctx)
		case <-ctx.Done():
			for { // drain what's already buffered
				select {
				case code := <-c.ch:
					counts[code]++
					continue
				default:
				}
				break
			}
			fctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			flush(fctx)
			return nil
		}
	}
}
```
</details>

- [ ] **Step 6:** Manual check: `make run`, hit a redirect 20× with curl in a loop, wait 5s, `GET /api/links/{code}`, and see `clicks: 20`. Ctrl-C right after 5 more hits, restart, and see 25 (needs Postgres). Commit: `feat(clicks): async batched click counting`.

---

## Phase 6 — Redis cache

### Task 6.1: CachedStore (decorator pattern)

**Concepts:** wrap one `Store` in another that has the same interface (a *decorator*); cache-aside; failing open; eventual consistency. The cached link's `Clicks` may be up to `CacheTTL` stale in `GET /api/links/{code}`. That's documented and accepted.

**Files:** Create `internal/redis/cache.go`, `cache_test.go`. Modify `cmd/server/main.go`. `go get github.com/redis/go-redis/v9`.

**Produces:**

```go
type CachedStore struct { next shortener.Store; rdb *goredis.Client; ttl time.Duration; logger *slog.Logger; now func() time.Time }
func New(next shortener.Store, rdb *goredis.Client, ttl time.Duration, logger *slog.Logger) *CachedStore
// Get: GET key "link:"+code → JSON-decode; on miss → next.Get → SET with TTL = min(ttl, time until ExpiresAt)
// Create/AddClicks: pass through. Delete: next.Delete, then DEL key.
// Any Redis error: log at warn, fall through to next (never fail a request because cache is down).
```

- [ ] **Step 1:** Tests (skip unless `TEST_REDIS_URL`): `storetest.Run` with `New(memory.New(), rdb, time.Minute, discard)`, after flushing Redis per subtest. Plus `TestCache_HitAvoidsNext`: a counting fake `next`, two Gets, so next.Get is called once. Plus `TestCache_DeleteInvalidates`. Plus `TestCache_RedisDown` (Review Focus #5): a client pointed at `127.0.0.1:1` makes Get still return the link from `next`.
- [ ] **Step 2:** FAIL → implement → PASS. Wire it in `run()`: if `cfg.RedisURL != ""`, wrap the store. The counter's `Flusher` is the wrapped store.
- [ ] **Step 3 (optional reading + stretch):** *cache stampede*: 1000 concurrent misses for one hot code all hit Postgres. Read about `golang.org/x/sync/singleflight` and add it to `Get` if you like. Commit: `feat(redis): cache-aside store decorator`.

---

## Phase 7 — Rate limiting

### Task 7.1: Per-IP limiter on link creation

**Concepts:** token bucket (`rate.Limiter`); a map of limiters guarded by a **mutex** (Task 1.1 again, now in real code); a background cleanup goroutine stopped by `ctx`; why trusting `X-Forwarded-For` blindly lets clients spoof their IP.

**Files:** Create `internal/httpapi/ratelimit.go`, `ratelimit_test.go`. Modify `routes.go` (wrap only `POST /api/links`), `server.go`, `cmd/server/main.go`. `go get golang.org/x/time/rate`.

**Produces:**

```go
type IPLimiter struct { mu sync.Mutex; visitors map[string]*visitor; rps rate.Limit; burst int; trustProxy bool; now func() time.Time }
type visitor struct { lim *rate.Limiter; lastSeen time.Time }
func NewIPLimiter(rps float64, burst int, trustProxy bool) *IPLimiter
func (l *IPLimiter) Allow(ip string) bool
func (l *IPLimiter) Cleanup(ctx context.Context, every, maxIdle time.Duration) // ticker loop; returns on ctx.Done
func clientIP(r *http.Request, trustProxy bool) string // RemoteAddr host; if trustProxy, first X-Forwarded-For entry
func rateLimit(l *IPLimiter, next http.Handler) http.Handler // 429 + Retry-After: 1 + JSON error
```

`NewHandler` becomes `NewHandler(logger *slog.Logger, svc *shortener.Service, baseURL string, limiter *IPLimiter) http.Handler`. Update the Task 2.2 tests to pass `NewIPLimiter(1000, 1000, false)`. `run()` starts `limiter.Cleanup(ctx, time.Minute, 3*time.Minute)` in the errgroup.

- [ ] **Step 1:** Tests. Burst 5, rps 1: 5 POSTs from `RemoteAddr "1.2.3.4:5555"` succeed and the 6th gets 429 with `Retry-After`. A different IP is unaffected. With `trustProxy=false`, varying `X-Forwarded-For` doesn't bypass the limit; with `trustProxy=true` it keys on the header. Redirects are never limited. Cleanup removes visitors idle longer than maxIdle (inject `now`). A 100-goroutine concurrent `Allow` test passes `-race`.
- [ ] **Step 2:** FAIL → implement → PASS. Commit: `feat(httpapi): per-ip rate limiting`.

---

## Phase 8 — Production polish

### Task 8.1: Readiness, Dockerfile, compose, CI

**Files:** Modify `routes.go`, `handlers.go` (add `GET /readyz`). Create `Dockerfile`, `.dockerignore`, `.github/workflows/ci.yml`. Modify `docker-compose.yml` (add an `app` service).

**Produces:** `type Pinger interface{ Ping(ctx context.Context) error }`; `NewHandler` gains a final `pingers ...Pinger` parameter that is passed through `addRoutes`. `handleReadyz(pingers ...Pinger)` returns 200 when every ping passes within 2s and 503 with `{"error":...}` otherwise. **Liveness vs readiness:** `/healthz` means "process alive, don't restart me"; `/readyz` means "dependencies OK, send me traffic".

- [ ] **Step 1:** Test `/readyz` with fake pingers: all ok gives 200, one failing gives 503. Implement. Wire the pgx pool and Redis client (via small adapter funcs) in `run()`.
- [ ] **Step 2:** Multi-stage Dockerfile. Stage 1 is `golang:1.27-alpine`: copy `go.mod`/`go.sum` first, run `go mod download` (layer caching), copy the source, then `CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /server ./cmd/server`. Stage 2 is `gcr.io/distroless/static-debian12:nonroot` with the binary and migrations. Check that `docker build -t shortener .` produces an image under 30 MB.
- [ ] **Step 3:** Add `app` to compose with `DATABASE_URL`, `REDIS_URL`, `depends_on` with healthchecks. Run migrations on startup with goose's library API and embedded `migrations/` (`//go:embed`), behind a `MIGRATE_ON_START` flag (default false; true in compose). `docker compose up --build`, then curl a full flow.
- [ ] **Step 4:** CI workflow on push/PR. Jobs: `lint` (golangci-lint-action), `test` (`go test -race ./...` plus integration tests with `services: postgres, redis` and the `TEST_*_URL` env set), `build` (`docker build`). Push to GitHub and see it green.
- [ ] **Step 5:** Update the README: architecture diagram (the package arrows), how to run, config table, endpoints. Commit: `chore: readiness, docker, ci`.

---

## After you finish

- Delete `learn/` or keep it as notes.
- Re-read Ben Johnson's article and Mat Ryer's post. They will read very differently now.
- Next reading: [ThreeDotsLabs/wild-workouts](https://github.com/ThreeDotsLabs/wild-workouts-go-ddd-example) (DDD/CQRS), and the [Go memory model](https://go.dev/ref/mem).
- Follow-up project idea: add auth (users own links) as a separate spec.
