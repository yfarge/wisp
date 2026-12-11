# wisp stage 7a: the daemon's foundation

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Ship `wispd`, a daemon that launchd starts at login. It listens on a Unix socket at `$XDG_STATE_HOME/wisp/wispd.sock` (mode 0600), serves only the owner's user id, and answers `GET /v1/health` and `GET /v1/version`. Add the wire types with a version handshake, a client that dials with a short budget, the hook spool's format and drain, the first parts of caller identity (the peer's pid from the socket, agent tokens issued and hashed), the launchd gateway, and `wisp daemon install|uninstall|status|logs`. The daemon does nothing else yet.

**Architecture:** All new code, beside the schema split and never inside it. The daemon is `wisp _daemon`, the same binary, so an upgrade replaces daemon and clients together. `apps/wispd` is a library package with `Run(ctx, opts) error`, and its code in `apps/wispd/internal/`, which the Go toolchain lets nothing outside `apps/wispd` import. The root `main.go`, the binary's composition root, routes the hidden `_daemon` command to `wispd.Run`, and is the one place allowed to import an `apps/*` unit. `lib/wire` holds the types that cross the socket, `lib/client` dials the socket, and `lib/client/spool` holds hook events while the daemon can't take them. `lib/gateway/launchd` is the only code that runs `launchctl`. `command/daemon.go` holds the four commands and reaches the daemon only through `lib/client`. `wispd` imports no `domain-*` package and opens no database in this stage. Stage 7b, after the schema split and stages 4 to 6, moves hooks, workflows, notifications, cleanup and backups into it.

**Tech Stack:** Go 1.26, `net/http` over a Unix socket, `golang.org/x/sys/unix` (peer credentials) and `github.com/google/uuid` (UUIDv7), both already in `go.sum` and becoming direct requirements. launchd through `launchctl bootstrap|bootout|print`.

**Spec:** `docs/design/2026-12-09-wisp-layered-architecture-design.md`: "Layers", "The daemon", "Who is calling", "Events", "Writing: workflows" (only for what 7b will host), "Getting there, in stages" (stage 7) and "Calls made for the build". Research: `docs/research/2026-12-10-daemon-and-clients.md` ("Single instance and stale detection", "Versions and upgrades", "The Claude Code hook path", "Packages and signatures"), `2026-12-10-caller-identity.md` ("Peer credentials on Unix sockets", "The decision", "Token format and the wire") and `2026-12-10-telling-users-from-agents.md` ("Verdict for wisp").

**Starts after:** `arch/lib-layout` (`7de1909`, shared packages under `lib/`). Branch `arch/7a-daemon` from it. It runs beside the schema split (`arch/3e2-2-sessions` and later steps); either may merge first. The only files both may change are generated or shared ones: `DEPENDENCIES.md` (regenerate it with `go run ./tools/deplint diagram`), `go.mod` and `go.sum` (`go mod tidy`), and `README.md` (different sections).

## Global Constraints

- **New code only.** This stage creates files under `apps/wispd/`, `lib/wire/`, `lib/client/`, `lib/gateway/launchd/` and `command/daemon.go`. It modifies only:
  - `main.go` (the hidden `_daemon` case and the `daemon` case with its usage lines) and `command/complete.go` (the `daemon` command and its subcommands);
  - `.deplint.rules.yml`, `tools/deplint/lint.go` and `tools/deplint/lint_test.go`, and the generated `DEPENDENCIES.md`;
  - `go.mod` and `go.sum`, `README.md`, and the `doc.go` of each package it fills.
- **Never touched:** any `lib/domain-*` package, `lib/gateway/sqlite`, `lib/common/qid` (the split adds the `Qid` type there), `command/status.go`, `command/rename.go`, `command/migrate.go`, `command/task.go`, `command/remove.go`, `command/setup.go`, `command/actor.go`, `pick/` and `taskhook/`. No schema migration.
- **Hooks keep running as today.** `wisp hook claude` and `wisp _hook` don't call the daemon in this stage, so nothing writes to the spool in production yet. The spool's format, `Put` and `Drain` are built and tested here; 7b points the hooks at them.
- **wispd needs no domain.** It imports `lib/wire`, `lib/client`, `lib/client/spool` and the standard library, plus `golang.org/x/sys/unix`. It opens no SQLite database.
- **A budget** is the longest a client waits for one call, from dialing to reading the reply. The client never retries inside a budget, never starts the daemon, and never decides what to do when the daemon is unavailable: its caller does.
- `go run ./tools/deplint lint`, `go run ./tools/deplint diagram` (no tracked change except `DEPENDENCIES.md`, regenerated and committed in Tasks 7a.4, 7a.5 and 7a.7, which change the rules), `go test ./... -count=1`, `GOOS=linux go vet ./...` and `golangci-lint` 2.15.0 (`GOOS=darwin`) pass at every commit. CI's merge gate runs the suite on Linux, so every test passes there too. Peer credentials have a darwin file and a linux file.
- **Tests never touch the owner's machine:**
  - Every test that resolves a default path sets `HOME` and `XDG_STATE_HOME` to its own folder first. Nothing opens `~/.local/state/wisp`.
  - The daemon is tested in-process, with its socket in `t.TempDir()`. macOS limits a socket path to 104 bytes, and `t.TempDir()` under `/var/folders` with a long test name passes that. So `clienttest.Paths(t)` uses `t.TempDir()` when the socket path fits, and otherwise a folder from `os.MkdirTemp("/tmp", "wd-")`, removed in `t.Cleanup`.
  - launchd is tested through a fake `launchctl` on `PATH` (`launchdtest.Fake`). Nothing loads a real LaunchAgent, and nothing runs `wisp daemon install` with the real `HOME`.
  - Binaries are built into test folders or `/private/tmp/claude-501/s/345525796130/scratchpad`, never into `~/.local/bin`.
  - A test signals only a `wispd` process it started itself, by its exact pid (`cmd.Process.Signal`). Never by pattern. Never tmux against the default server.
- Task numbers are `7a.1` to `7a.7`, so they can't collide with the split's global task numbers.

## Files wispd keeps

All in `$XDG_STATE_HOME/wisp/`, or `~/.local/state/wisp/` when it's unset. The folder is mode 0700.

| File | Written by | Purpose |
|---|---|---|
| `wispd.lock` | wispd: `flock(LOCK_EX\|LOCK_NB)`, held for its whole life | One daemon per user. Never deleted: deleting a lock file lets a third process lock a new file while the second still holds the old one |
| `wispd.sock` | wispd, only while it holds the lock | The socket, mode 0600 |
| `spool/tmp/`, `spool/new/`, `spool/bad/` | hooks write (7b); wispd drains | One file per hook event the daemon couldn't take |
| `logs/wispd.log` | launchd: the daemon's stdout and stderr | The daemon's log, panics included. No rotation in 7a: it logs only starts, stops, refusals and drains |
| `~/Library/LaunchAgents/dev.wisp.daemon.plist` | `wisp daemon install` | The launch agent: `RunAtLoad`, `KeepAlive = {SuccessfulExit: false}` |

## Budgets

| Caller | Budget | Why |
|---|---|---|
| A status hook (`client.HookBudget`) | 30 ms | The design's figure: about 100 times the expected round trip, and short enough that an agent never notices |
| The tool permission router (`client.RouterBudget`) | 150 ms | The design says the router answers "ask" after about 200 ms. The 50 ms left covers starting the process, reading Claude's JSON from stdin and writing the answer |
| `wisp daemon status` and "is the daemon up" (`client.ProbeBudget`) | 300 ms | Long enough for a daemon under load, short enough for a prompt |
| Commands (`client.CommandBudget`) | 2 s | The design's wait for a command; 7b adds the launchd kick before it |

## Left for 7b

- Hook, router and command endpoints; the hooks' spool fallback and the applier the daemon drains into; asking launchd to start the daemon (`launchctl kickstart`) from clients.
- The caller's actor. 7a gathers evidence only (peer uid and pid, the token's claim, the tmux pane hint). Walking the peer's parents to find a harness needs the pane table and agent records the split is reshaping. **No 7b endpoint may authorize on 7a's evidence alone.**
- Storing token hashes. That needs `agent.token_hash`, a column the design's data model lists and today's schema lacks. 7b adds it with a migration after the split, together with `wisp agent <harness> --` and the `SessionStart` hook that hand an agent its token. The token code then moves to `domain-agent/caller`, its home in the design.
- Refusing `wisp daemon install` to agents through the policy file. `lib/domain-platform-policy` is off limits here, so 7a checks `isAgent()` directly and 7b adds the rule.
- `wispd.json`, idle exit and log rotation.

## Calls made in this plan

Each is reversible.

1. **The daemon is `wisp _daemon`**, the same binary, as the design says, so daemon and clients are always one build on disk. `apps/wispd` is a library (`Run`, `ExitCode`), and the root `main.go` routes `_daemon` to it. The launchd plist runs `<wisp executable> _daemon`.
2. **`apps/wispd/internal/`** holds the daemon's packages, so only `apps/wispd` can import them. deplint gets its own check as well (Task 7a.7): nothing imports an `apps/*` unit except the root `main` package.
3. **The spool lives in `lib/client/spool`**, since the design puts it in `client`. The daemon imports it to drain.
4. **Caller identity is evidence, not a verdict.** The token's shape is parsed in `wire`. Issuing, hashing and matching live in `apps/wispd/internal/caller` until 7b moves them to `domain-agent/caller`.
5. **Envelope ids are UUIDv7**, so spool file names sort by time. The design's `qid::event:` prefix comes with the split's qid step.
6. **The router's client budget is 150 ms**, so that "ask" reaches Claude within about 200 ms in all.
7. **A socket path over 103 bytes is refused**, not moved to `$TMPDIR` as the research note suggests.
8. **The daemon restarts itself when its socket file goes away**, as well as when its binary changes.

## Review Focus

1. **A stale socket file after a crash.** After `kill -9`, the kernel frees `wispd.lock` and the socket file stays. A client that dials it gets `ECONNREFUSED`, which the client reports as `ErrDown` at once, never a hang. The next daemon takes the lock first, then removes the file only if it is a socket, then listens. A regular file at the socket's path is refused and left in place. A daemon that loses the lock never touches the socket. While a daemon runs, it checks every 10 s that its socket file is still the one it created; if the file is gone or replaced, it exits 75 and launchd starts it again.
2. **Two daemons started at once.** Exactly one gets the lock. The other exits 0 before touching the socket, so launchd's `KeepAlive = {SuccessfulExit: false}` doesn't restart it in a loop. This holds within one process too (`flock` is per open file), which the in-process tests rely on. The lock file is never deleted.
3. **Version skew between the client and the daemon after an upgrade.** There's one binary, so skew means only a daemon process started before the new `wisp` was installed.
   - The daemon watches its own executable every 10 s. When it changes, the daemon shuts down and exits 75, and launchd starts the new build after its throttle interval (10 s). The gap is at most about 20 s.
   - Inside that gap, every request and reply carries `Wisp-Build` and `Wisp-API`. The daemon answers a client whose API is outside `[MinAPI, API]` with 426 and `api_mismatch`. `/v1/health` and `/v1/version` answer any API, and their JSON shapes only ever gain fields.
   - `client.Check` returns `*SkewError`, and `Compatible()` says whether calls still work (the API is in range and only the builds differ).
4. **The hook spool under disk-full or permission errors.**
   - `Put` writes to `tmp/` and renames into `new/`, so a reader never sees half a file. It removes its temp file when the write fails and returns the error. 7b's hook logs it and exits 0. It refuses at 50,000 files with `ErrFull`. A spool folder it can't write, or one another user owns, is an error, never a panic.
   - `Drain` keeps every file whose batch failed to apply. Files it can't read go to `bad/`: not JSON, an unknown format, a name that isn't the envelope's id, a symlink or anything that isn't a regular file. It never follows a symlink. When removing an applied file fails, it skips that id for the rest of the process's life and reports the error. The applier must be idempotent by envelope id: 7b's inbox table keys on it.
   - The 7a daemon has no applier. It counts and sweeps the spool but never empties `new/`.
5. **A caller that isn't the owner's uid.** The folder is 0700 and the socket 0600. Behind that, the daemon reads the peer's uid and pid once per connection (`LOCAL_PEERCRED` and `LOCAL_PEERPID` on macOS, `SO_PEERCRED` on Linux). A request from any other uid gets 403 `not_owner`, health and version included, before any handler runs, and the log names its uid and pid. A peer whose credentials can't be read is refused the same way.
6. **A socket path longer than 103 bytes** (a long `XDG_STATE_HOME`). The daemon and `wisp daemon install` refuse it with a message naming the path and its length. There's no fallback folder, so client and daemon can't end up disagreeing about where the socket is.

---

### Task 7a.1: wire: the version handshake, errors and the hook envelope

**Files:**
- Create: `lib/wire/wire.go`, `lib/wire/build.go`, `lib/wire/envelope.go`, `lib/wire/token.go`; modify `lib/wire/doc.go`
- Modify: `go.mod` (`github.com/google/uuid` becomes direct)
- Test: `lib/wire/wire_test.go`, `build_test.go`, `envelope_test.go`, `token_test.go`

**Interfaces:**
- Produces (`wire` imports no wisp package):
  ```go
  const (
      API    = 1 // bump on an incompatible change
      MinAPI = 1 // the oldest client API the daemon still serves

      HeaderBuild    = "Wisp-Build"
      HeaderAPI      = "Wisp-API"
      HeaderMinAPI   = "Wisp-Min-API" // replies only
      HeaderClient   = "Wisp-Client"  // cli | hook | router | picker
      HeaderAgent    = "Wisp-Agent"   // the agent token, as WISP_AGENT holds it
      HeaderTmuxPane = "Wisp-Tmux-Pane"
      EnvAgent       = "WISP_AGENT"

      PathHealth  = "/v1/health"
      PathVersion = "/v1/version"

      ExitRestart = 75 // wispd wants launchd to start it again
  )

  type Health struct{ OK bool `json:"ok"` }
  type Version struct {
      Build   string    `json:"build"`
      API     int       `json:"api"`
      MinAPI  int       `json:"min_api"`
      PID     int       `json:"pid"`
      Started time.Time `json:"started"`
      Exe     string    `json:"exe"`
  }

  const (
      CodeNotOwner    = "not_owner"
      CodeAPIMismatch = "api_mismatch"
      CodeNotFound    = "not_found"
      CodeInternal    = "internal"
  )
  type Error struct {
      Code    string `json:"code"`
      Message string `json:"message"`
  }
  func (e *Error) Error() string

  // Accepts reports whether a daemon serving [minAPI, api] takes a client at clientAPI.
  func Accepts(minAPI, api, clientAPI int) bool

  // BuildOf names a binary's build: the first 12 characters of vcs.revision,
  // with "+dirty" when vcs.modified is true; "devel" with no VCS settings.
  func BuildOf(info *debug.BuildInfo, ok bool) string
  func ThisBuild() string // BuildOf(debug.ReadBuildInfo())

  const EnvelopeFormat = 1
  // HookEnvelope is one hook call, as sent to wispd or left in the spool.
  // It only gains optional fields; an incompatible change is a new format.
  type HookEnvelope struct {
      Format  int             `json:"format"`
      ID      string          `json:"id"`      // UUIDv7: the idempotency key and the spool file's name
      At      time.Time       `json:"at"`      // when the hook ran; orders late events
      Harness string          `json:"harness"` // claude
      Event   string          `json:"event"`
      Pane    string          `json:"pane,omitempty"` // $TMUX_PANE
      PPID    int             `json:"ppid,omitempty"`
      Cwd     string          `json:"cwd,omitempty"`
      Agent   string          `json:"agent,omitempty"` // the agent id from WISP_AGENT, never its secret
      Payload json.RawMessage `json:"payload"`
  }
  func NewEnvelope(harness, event string, payload []byte, now time.Time) (HookEnvelope, error)
  func (e HookEnvelope) Valid() error

  // ParseAgentToken splits wa1.<agent-id>.<secret>. The agent id is 1-64
  // printable ASCII characters without '.' or space; the secret is 22
  // base64url characters (16 bytes). It checks the shape only.
  func ParseAgentToken(tok string) (agentID, secret string, ok bool)
  ```

- [ ] **Step 1:** Write the failing tests:
  - `TestAcceptsAClientInsideTheDaemonsRange`: a table for `Accepts(1, 2, n)`, false for 0 and 3, true for 1 and 2;
  - `TestErrorReadsAsCodeAndMessage`;
  - `TestHealthAndVersionKeepTheirJSONNames`: marshal each and compare with a fixed JSON string. These two shapes must never lose or rename a field, since every build reads them;
  - `TestBuildOfNamesTheRevision`: a hand-built `debug.BuildInfo` gives 12 characters, `+dirty` when `vcs.modified=true`, and `devel` with no VCS settings or `ok == false`;
  - `TestNewEnvelopeGetsATimeOrderedID`: two envelopes made 1 ms apart have ids that sort in time order and parse as UUIDv7; `Format` is 1 and `At` is `now`;
  - `TestEnvelopeRoundTripsThroughJSON`;
  - `TestValidRefusesABadEnvelope`: a table covering an unknown format, an id that isn't a UUIDv7, a missing harness or event, and a payload that isn't JSON;
  - `TestParseAgentToken`: a table covering a good token, the wrong prefix, two parts, four parts, an empty id, an id with a space, a secret of the wrong length, and a secret that isn't base64url.
- [ ] **Step 2:** Run `go test ./lib/wire -count=1`. Expected: FAIL (undefined: `Accepts`, …).
- [ ] **Step 3:** Implement. `NewEnvelope` uses `uuid.NewV7`. Run `go mod tidy`.
- [ ] **Step 4:** Run the full suite, deplint, `GOOS=linux go vet ./...` and lint. Expected: PASS.
- [ ] **Step 5:** Commit: `wire: version handshake, errors and the hook envelope`.

### Task 7a.2: client: dial, call, and "is the daemon up"

**Files:**
- Create: `lib/client/paths.go`, `lib/client/client.go`, `lib/client/errors.go`; modify `lib/client/doc.go`
- Create: `lib/client/clienttest/clienttest.go` (test helpers other packages' tests import)
- Test: `lib/client/paths_test.go`, `lib/client/client_test.go`

**Interfaces:**
- Produces:
  ```go
  // Paths are the files in "Files wispd keeps".
  type Paths struct{ Dir, Socket, Lock, Spool, Log string }
  func DefaultPaths() Paths       // $XDG_STATE_HOME/wisp, else ~/.local/state/wisp
  func PathsIn(dir string) Paths
  const MaxSocketPath = 103
  func (p Paths) Check() error    // the socket path fits; the error names the path and its length

  const (
      HookBudget    = 30 * time.Millisecond
      RouterBudget  = 150 * time.Millisecond
      ProbeBudget   = 300 * time.Millisecond
      CommandBudget = 2 * time.Second
  )

  var (
      ErrUnavailable = errors.New("wispd is unavailable")
      ErrDown        error // no socket, or nothing listening (ENOENT, ECONNREFUSED); Is ErrUnavailable
      ErrTimeout     error // no reply within the budget; Is ErrUnavailable
  )
  // SkewError: the daemon is another build, or doesn't serve this client's API.
  type SkewError struct {
      ClientBuild, DaemonBuild           string
      ClientAPI, DaemonMinAPI, DaemonAPI int
  }
  func (e *SkewError) Error() string
  func (e *SkewError) Compatible() bool // the API is in range: calls still work

  type Option func(*Client)
  func WithBuild(build string) Option              // wire.ThisBuild() by default
  func WithKind(kind string) Option                // the Wisp-Client header
  func WithEnv(getenv func(string) string) Option  // where WISP_AGENT and TMUX_PANE come from; os.Getenv by default
  func WithAPI(api int) Option                     // tests: an older or newer client

  type Client struct{ /* socket, build, kind, api, getenv */ }
  func New(socket string, opts ...Option) *Client
  func (c *Client) Health(ctx context.Context, budget time.Duration) (wire.Health, error)
  func (c *Client) Version(ctx context.Context, budget time.Duration) (wire.Version, error)
  func (c *Client) Up(ctx context.Context, budget time.Duration) bool
  // Check is Version, then *SkewError (with the version) when the build or API differs.
  func (c *Client) Check(ctx context.Context, budget time.Duration) (wire.Version, error)
  // Do sends one JSON request within budget and decodes the reply into out.
  // A 426 is a *SkewError; any other non-2xx reply is a *wire.Error. 7b's endpoints use it.
  func (c *Client) Do(ctx context.Context, budget time.Duration, method, path string, in, out any) error
  ```
  Each call gets its own connection (keep-alives off: clients are short-lived processes), and the budget is one `context.WithTimeout` over dial, request and reply. Every request carries `Wisp-Build`, `Wisp-API` and `Wisp-Client`, plus `Wisp-Agent` and `Wisp-Tmux-Pane` when `WISP_AGENT` and `TMUX_PANE` are set. The client adds nothing else about identity.
- Produces, in `clienttest`:
  ```go
  func Paths(t testing.TB) client.Paths                    // see Global Constraints
  func Stub(t testing.TB, h http.Handler) client.Paths      // a plain http.Server on Paths(t).Socket, closed in Cleanup
  ```

- [ ] **Step 1:** Write the failing tests:
  - `TestDefaultPathsFollowXDGStateHome` and `TestDefaultPathsFallBackToLocalState` (both set `HOME`; the second unsets `XDG_STATE_HOME`);
  - `TestCheckRefusesASocketPathOverTheLimit`;
  - `TestHealthAgainstAStub`;
  - `TestEveryRequestCarriesTheBuildAPIClientAndAgentHeaders`: the stub records headers; `Wisp-Agent` and `Wisp-Tmux-Pane` come from `WithEnv`, and are absent when unset;
  - `TestNoSocketIsDown`: `errors.Is(err, ErrDown)` and `ErrUnavailable`;
  - `TestAStaleSocketFileIsDown`: a listener closed with `SetUnlinkOnClose(false)` leaves its file; the call fails with `ErrDown` well inside a 1 s budget;
  - `TestAHungDaemonTimesOutWithinTheBudget`: the stub's handler blocks until cleanup; a 50 ms budget gives `ErrTimeout` in under 1 s;
  - `TestUpIsFalseWhenDownAndTrueWhenAnswering`;
  - `TestCheckReportsBuildSkew`: the stub's version has another build: `*SkewError`, `Compatible()` true, and the version is still returned;
  - `TestCheckReportsAPISkew`: the stub's `MinAPI` is 2: `Compatible()` false;
  - `TestA426IsASkewError` and `TestAnErrorReplyIsAWireError` (404 `not_found`).
- [ ] **Step 2:** Run `go test ./lib/client/... -count=1`. Expected: FAIL.
- [ ] **Step 3:** Implement. Classify dial errors with `errors.Is(err, syscall.ENOENT)` and `syscall.ECONNREFUSED`, and a deadline with `context.DeadlineExceeded`.
- [ ] **Step 4:** Run the full suite, deplint, `GOOS=linux go vet ./...` and lint. Expected: PASS.
- [ ] **Step 5:** Commit: `client: dial wispd's socket within a budget, and tell down from slow`.

### Task 7a.3: The hook spool

**Files:**
- Create: `lib/client/spool/spool.go`, `lib/client/spool/drain.go`
- Test: `lib/client/spool/spool_test.go`, `lib/client/spool/drain_test.go`

**Interfaces:**
- Produces (`spool` imports `wire`):
  ```go
  var ErrFull = errors.New("the hook spool is full")
  const MaxFiles = 50000

  type Spool struct{ /* dir; ids whose removal failed */ }
  // Open makes tmp/, new/ and bad/ at mode 0700. It refuses a folder another user owns.
  func Open(dir string) (*Spool, error)
  // Put writes e to tmp/<id>.json (O_EXCL, 0600, no fsync), then renames it to new/<id>.json.
  // On any failure it removes its temp file. ErrFull at MaxFiles files in new/.
  func (s *Spool) Put(e wire.HookEnvelope) error

  type Counts struct{ New, Tmp, Bad int }
  func (s *Spool) Count() (Counts, error)
  // Drain reads new/ in name order, hands apply up to batch envelopes at a time,
  // and removes a batch's files once apply returns nil. It stops at the first
  // apply error, keeping that batch and the rest. Unreadable entries go to bad/.
  func (s *Spool) Drain(ctx context.Context, batch int, apply func(context.Context, []wire.HookEnvelope) error) (applied int, err error)
  // Sweep removes files in tmp/ older than olderThan: hooks killed mid-write.
  func (s *Spool) Sweep(now time.Time, olderThan time.Duration) (removed int, err error)
  ```
  Unexported seams for the tests: `writeFile` (to inject `ENOSPC`), `removeFile` (to fail a removal), `ownerOf` (to fake another user's folder) and `maxFiles`.

- [ ] **Step 1:** Write the failing tests:
  - `TestOpenMakesPrivateFolders`;
  - `TestOpenRefusesAFolderAnotherUserOwns` (through `ownerOf`);
  - `TestPutLeavesOneFileNamedByItsID`: `new/<id>.json`, mode 0600, round-trips; `tmp/` is empty;
  - `TestPutsAtOnceDontInterleave`: 50 goroutines, 50 files that each parse;
  - `TestPutRemovesItsTempFileWhenTheWriteFails`: `writeFile` returns `ENOSPC`; the error `Is` `syscall.ENOSPC`, and `tmp/` and `new/` are empty;
  - `TestPutIntoAFolderItCantWriteFailsCleanly`: `new/` at 0500 (skipped as root); an error, and nothing left in `tmp/`;
  - `TestPutRefusesAFullSpool`: `maxFiles` = 3; the fourth `Put` is `ErrFull` and writes nothing;
  - `TestPutRefusesAnInvalidEnvelope`;
  - `TestDrainAppliesInIDOrderInBatches`: five envelopes put out of order, batch 2: apply sees `[1 2] [3 4] [5]`; `new/` ends empty;
  - `TestDrainKeepsTheFilesWhenApplyFails`: apply fails on the second batch; the first batch's files are gone, the rest stay, and the error is returned;
  - `TestDrainMovesWhatItCantReadToBad`: not JSON, an unknown format, a name that isn't the id, a symlink (moved as a link; its target untouched) and a folder. Apply never sees them;
  - `TestDrainDoesntApplyTwiceWhenRemovingFails`: `removeFile` fails; a second `Drain` skips those ids and reports the error;
  - `TestDrainStopsWhenTheContextEnds`;
  - `TestSweepRemovesOnlyStaleTempFiles`;
  - `TestCountCountsEachFolder`.
- [ ] **Step 2:** Run `go test ./lib/client/spool -count=1`. Expected: FAIL.
- [ ] **Step 3:** Implement. `Drain` uses `os.Lstat` on every entry and moves with `os.Rename`, so it never follows a link.
- [ ] **Step 4:** Run the full suite, deplint, `GOOS=linux go vet ./...` and lint. Expected: PASS.
- [ ] **Step 5:** Commit: `spool: hooks leave events for wispd as one file each`.

### Task 7a.4: wispd's HTTP server: owner check, handshake, caller evidence

**Files:**
- Create: `apps/wispd/internal/caller/peer.go`, `peer_darwin.go`, `peer_linux.go`, `evidence.go`, `token.go`
- Create: `apps/wispd/internal/server/server.go`, `apps/wispd/internal/server/middleware.go`
- Modify: `go.mod` (`golang.org/x/sys` becomes direct)
- Modify: `.deplint.rules.yml` (`apps/wispd: [domain-*, wire, client, gateway/*, common/*]`: adds `client`, which the server's tests and Task 7a.5's daemon import), `DEPENDENCIES.md` (generated)
- Test: `apps/wispd/internal/caller/peer_test.go`, `token_test.go`, `evidence_test.go`; `apps/wispd/internal/server/server_test.go`

**Interfaces:**
- Produces, in `caller`:
  ```go
  type Peer struct{ UID, PID int }
  // PeerOf reads the other end of a Unix connection: LOCAL_PEERCRED and
  // LOCAL_PEERPID on darwin, SO_PEERCRED on linux. Anything else is an error.
  func PeerOf(c net.Conn) (Peer, error)

  // TokenClaim is what a request's Wisp-Agent header says. Nothing checks it
  // against a stored hash until 7b adds agent.token_hash.
  type TokenClaim struct {
      Sent, WellFormed bool
      AgentID          string
      /* secret, unexported */
  }
  func (t TokenClaim) Matches(hash [32]byte) bool // constant time
  func (t TokenClaim) String() string             // never prints the secret

  // Evidence is what the daemon knows about a request's caller. 7b turns it
  // into an actor; nothing in 7a authorizes on it.
  type Evidence struct {
      Peer     Peer
      Client   string // Wisp-Client
      TmuxPane string // Wisp-Tmux-Pane: a hint only
      Token    TokenClaim
  }
  func FromRequest(r *http.Request, p Peer) Evidence
  func WithEvidence(ctx context.Context, e Evidence) context.Context
  func FromContext(ctx context.Context) (Evidence, bool)

  const SecretBytes = 16
  // Issue makes wa1.<agentID>.<secret> and the sha256 of its secret.
  func Issue(agentID string, rand io.Reader) (token string, hash [32]byte, err error)
  func HashSecret(secret string) [32]byte
  ```
- Produces, in `server`:
  ```go
  type Config struct {
      Build         string
      UID, PID      int       // the daemon's; every other uid is refused
      Started       time.Time
      Exe           string
      PeerOf        func(net.Conn) (caller.Peer, error) // caller.PeerOf by default
      ShutdownGrace time.Duration                       // 5 s by default
      Logf          func(format string, args ...any)
  }
  type Server struct{ /* … */ }
  func New(cfg Config) *Server
  // Handle adds a route. Routes other than health and version get the API check. 7b's endpoints come in here.
  func (s *Server) Handle(pattern string, h http.Handler)
  func (s *Server) Handler() http.Handler
  // Serve runs until ctx ends, then shuts down within ShutdownGrace. Every
  // request's context derives from ctx, so streams added later end with it.
  func (s *Server) Serve(ctx context.Context, ln net.Listener) error
  ```
  Order on every request:
  1. Reply headers: `Wisp-Build`, `Wisp-API`, `Wisp-Min-API`, on every reply, errors included.
  2. The owner check: the `Peer` read once per connection in `ConnContext`; another uid, or a read error, gets 403 `not_owner`.
  3. The API check, except for health and version: a `Wisp-API` outside `[MinAPI, API]` gets 426 `api_mismatch`.
  4. The caller's `Evidence` into the context.
  5. The route. Unknown paths get 404 `not_found`.
  
  The log names the peer's uid and pid and the token's agent id, never the token itself.

- [ ] **Step 1:** Write the failing tests:
  - caller:
    - `TestPeerOfReadsTheConnectingProcess`: a socket from `clienttest.Paths`, dialled by the test; `UID` is `os.Getuid()` and `PID` is `os.Getpid()`;
    - `TestPeerOfRefusesAConnThatIsntUnix` (`net.Pipe`);
    - `TestIssueMakesATokenThatParsesAndMatchesItsHash`;
    - `TestIssueRefusesAnAgentIDTheFormatCantCarry` (empty, or with a `.`);
    - `TestMatchesIsFalseForAnotherSecret`;
    - `TestEvidenceFromRequest`: a well-formed token, a malformed one (`Sent` true, `WellFormed` false, no agent id), and none; the pane and client headers are copied;
    - `TestEvidenceNeverPrintsTheSecret`: `fmt.Sprintf("%+v", ev)` doesn't contain the secret.
  - server, each serving on a socket from `clienttest.Paths` and called through `client.New`:
    - `TestHealthAnswersTheOwner`;
    - `TestVersionNamesTheBuildAndProcess`;
    - `TestEveryReplyCarriesTheDaemonsBuildAndAPI`: on 200, 403, 404 and 426;
    - `TestACallerWithAnotherUIDIsRefused`: `Config.UID` is `os.Getuid()+1`; health gets 403 `not_owner`, and a route's handler never runs; the log line names the peer's uid and pid;
    - `TestAPeerThatCantBeReadIsRefused`: `Config.PeerOf` fails;
    - `TestAClientOutsideTheAPIRangeGets426`: a test route; `WithAPI(0)` and `WithAPI(API+1)`; its handler never runs;
    - `TestHealthAndVersionAnswerAnyAPI`: `WithAPI(99)`;
    - `TestHandlersSeeTheCallersEvidence`: a test route reads `caller.FromContext`; the peer's pid is the test's, and the token's agent id is set;
    - `TestUnknownPathIsNotFound`;
    - `TestServeEndsWhenItsContextEnds`: with a request blocked in a test route and `ShutdownGrace` 100 ms, `Serve` returns within 1 s.
- [ ] **Step 2:** Run `go test ./apps/wispd/... -count=1`. Expected: FAIL.
- [ ] **Step 3:** Implement. Read the peer inside `SyscallConn().Control`. Run `go mod tidy`. Change the rule, then run `go run ./tools/deplint diagram`. Expected: `DEPENDENCIES.md` gains `apps/wispd --> client` and nothing else changes.
- [ ] **Step 4:** Run the full suite, deplint, `GOOS=linux go vet ./...` and lint. Expected: PASS. Then `grep -rn 'lib/domain-' apps/wispd`. Expected: no matches.
- [ ] **Step 5:** Commit: `wispd: serve health and version to the owner, with the caller's evidence`.

### Task 7a.5: wispd the process: one per user, its socket, the spool timer, restarts

**Files:**
- Create: `apps/wispd/wispd.go`, `apps/wispd/watch.go`; modify `apps/wispd/doc.go` (still `package wispd`, a library)
- Create: `apps/wispd/internal/instance/instance.go`
- Modify: `main.go` (the hidden `_daemon` case, and `_daemon` in `background`), `.deplint.rules.yml` (`main: [command, log, apps/wispd]`), `DEPENDENCIES.md` (generated)
- Test: `apps/wispd/internal/instance/instance_test.go`, `apps/wispd/wispd_test.go`; new `command/daemon_e2e_test.go`, `main_test.go`, `command/complete_test.go`. The process tests live in `command` because they build and run the binary, and deplint lets only `command`, gateways, tools and `scripts` run commands. `command` already builds `wisp` for its sandbox (`builtWisp`), and these tests need no tmux.

**Interfaces:**
- Produces, in `instance`:
  ```go
  var ErrRunning = errors.New("another wispd holds the lock")

  type Instance struct{ /* the lock file, held */ }
  // Acquire opens (creating, 0600) and flocks the lock file; ErrRunning when it's held.
  func Acquire(lockPath string) (*Instance, error)
  // Listen removes a socket file left at path (only a socket; anything else is
  // an error naming it), listens, and makes the socket 0600. The folder must be
  // 0700 and the caller's own.
  func (i *Instance) Listen(path string) (*net.UnixListener, error)
  // Release closes the lock file. It never deletes it.
  func (i *Instance) Release() error
  ```
- Produces, in `wispd`:
  ```go
  var (
      ErrRunning = instance.ErrRunning
      ErrRestart = errors.New("wispd's executable or socket changed")
  )

  type Options struct {
      Paths      client.Paths
      Build      string
      UID, PID   int
      Exe        string        // the wisp executable, watched for changes; "" turns the watch off
      WatchEvery time.Duration // 10 s: the executable and the socket file
      DrainEvery time.Duration // 2 s
      SweepAfter time.Duration // 1 h: stale files in spool/tmp
      // Apply takes drained hook events. nil until 7b: then the spool is
      // counted and swept, and nothing in new/ is removed.
      Apply func(context.Context, []wire.HookEnvelope) error
      Now   func() time.Time
      Logf  func(format string, args ...any)
      Ready func() // tests: called once it serves
  }
  // Run: Paths.Check, the folder 0700 and the owner's, Acquire, Listen, serve;
  // drain and sweep the spool at start and every DrainEvery; watch Exe and the
  // socket file every WatchEvery. Returns nil when ctx ends, ErrRunning when
  // the lock is held, ErrRestart when the executable or socket changed.
  func Run(ctx context.Context, opts Options) error
  // ExitCode is the process's exit code for Run's error: 0 for nil and
  // ErrRunning (so launchd's KeepAlive doesn't loop), wire.ExitRestart (75)
  // for ErrRestart, and 1 for anything else.
  func ExitCode(err error) int
  ```
- `main.go` is the binary's composition root and the one place that imports an `apps/*` unit. `wisp _daemon` is hidden: it isn't in the usage text or completion. It builds `Options` and calls `wispd.Run` under `signal.NotifyContext` (SIGTERM, SIGINT), then `os.Exit(wispd.ExitCode(err))`:
  - `Paths` is `client.DefaultPaths()` and `Build` is `wire.ThisBuild()`;
  - `Exe` is `process.Self()`, so installing a new `wisp` restarts the daemon;
  - it logs to stderr with `log/slog`.

- [ ] **Step 1:** Write the failing tests:
  - instance:
    - `TestAcquireTakesTheLock`;
    - `TestASecondAcquireIsErrRunning`: in the same process, on a second open file;
    - `TestReleaseLetsTheNextAcquire`;
    - `TestReleaseKeepsTheLockFile`;
    - `TestListenRemovesAStaleSocket`: a socket file left by a listener closed with `SetUnlinkOnClose(false)`;
    - `TestListenRefusesAFileThatIsntASocket`: a regular file stays, and the error names it;
    - `TestListenMakesTheSocketOwnerOnly`: socket 0600, folder 0700;
    - `TestListenRefusesAPathOverTheLimit`.
  - wispd, in-process, each with `clienttest.Paths`:
    - `TestRunServesUntilItsContextEnds`: health answers after `Ready`; after cancel, `Run` returns nil, the socket file is gone, and `Acquire` succeeds;
    - `TestASecondRunIsErrRunningAndTheFirstKeepsServing`: the second returns `ErrRunning` without touching the socket, and health still answers;
    - `TestRunAfterACrashServesOnTheStaleSocket`: a socket file left in place with the lock free;
    - `TestRunRefusesAStateFolderAnotherUserOwns` (through an owner seam, as in spool);
    - `TestRunDrainsTheSpoolAtStartAndOnItsTimer`: envelopes put before `Run` are applied before `Ready`; one put afterwards is applied within a few ticks of a 20 ms `DrainEvery`;
    - `TestRunWithoutAnApplierLeavesTheSpoolAlone`: after several ticks, `new/` keeps its files and a stale `tmp/` file is swept;
    - `TestRunRestartsWhenItsExecutableChanges`: `Exe` is a temp file, rewritten; `ErrRestart` within a few ticks of a 20 ms `WatchEvery`;
    - `TestRunRestartsWhenItsSocketIsRemoved`;
    - `TestExitCode`: nil and `ErrRunning` give 0, `ErrRestart` 75, anything else 1.
  - the process, in `command/daemon_e2e_test.go`, running the test-built `wisp` (`builtWisp(t)`) as `wisp _daemon` with its own `HOME` and `XDG_STATE_HOME` (from `clienttest.Paths`), and signalling only the pid it started:
    - `TestDaemonServesAndStopsOnSIGTERM`: `client.Up` within 2 s; SIGTERM to its pid; it exits 0, the socket file is gone, and stderr has a start line and a stop line;
    - `TestDaemonAfterKill9ServesAgain`: SIGKILL to its pid leaves the socket file; a second `wisp _daemon` serves;
    - `TestTwoDaemonsStartedAtOnceLeaveOneServing`: one exits 0 and says another holds the lock; the other answers health; then SIGTERM to that one;
  - hidden: `TestDaemonIsHidden` in the root `main_test.go` (`usage` doesn't mention `_daemon`), and `TestCompletionHidesTheDaemon` in `command/complete_test.go`.
- [ ] **Step 2:** Run `go test . ./apps/wispd/... ./command -run 'Run|Acquire|Release|Listen|ExitCode|Daemon|Hid' -count=1`. Expected: FAIL.
- [ ] **Step 3:** Implement. The watch compares `os.Stat` of `Exe` (size, mtime, inode) and of the socket path (inode) with what it saw at start. Change the `main` rule, then run `go run ./tools/deplint diagram`. Expected: `DEPENDENCIES.md` gains `main --> apps/wispd` and nothing else changes.
- [ ] **Step 4:** Run the full suite, deplint, `GOOS=linux go vet ./...` and lint. Expected: PASS.
- [ ] **Step 5:** Commit: `wispd: wisp _daemon, one per user on its socket, restarted when wisp changes`.

### Task 7a.6: launchd: write, load, unload and read wispd's launch agent

**Files:**
- Create: `lib/gateway/launchd/launchd.go`, `plist.go`, `print.go`; modify `lib/gateway/launchd/doc.go`
- Create: `lib/gateway/launchd/launchdtest/fake.go`, `lib/gateway/launchd/testdata/dev.wisp.daemon.plist`
- Test: `lib/gateway/launchd/launchd_test.go`, `plist_test.go`, `print_test.go`

**Interfaces:**
- Produces (imports no wisp package):
  ```go
  const Label = "dev.wisp.daemon"
  var ErrNoLaunchctl = errors.New("launchctl not found on PATH")

  type Job struct {
      Label   string
      Program string            // absolute path to the wisp executable
      Args    []string          // ["_daemon"]; ProgramArguments is Program, then Args
      Env     map[string]string // EnvironmentVariables
      LogPath string            // StandardOutPath and StandardErrorPath
  }
  func PlistPath(home string) string // <home>/Library/LaunchAgents/<Label>.plist
  // Plist renders RunAtLoad true and KeepAlive {SuccessfulExit: false}, with
  // keys sorted. It refuses a relative Program.
  func Plist(j Job) ([]byte, error)

  type Command []string // launchctl's arguments
  // InstallCommands is what Install runs, for --dry-run: bootout first only when loaded.
  func InstallCommands(uid int, label, plistPath string, loaded bool) []Command
  // Install writes plist to plistPath (0644, through a temp file and rename,
  // making LaunchAgents/), then: print; bootout gui/<uid>/<label> when loaded;
  // bootstrap gui/<uid> <plistPath>. A failure carries launchctl's output.
  func Install(uid int, label, plistPath string, plist []byte) error
  // Uninstall boots it out when loaded and removes the plist; nothing installed is fine.
  func Uninstall(uid int, label, plistPath string) error

  type State struct {
      Loaded, Running bool
      PID             int
      Program         string
      LastExit        string
  }
  // Status runs launchctl print gui/<uid>/<label>; exit 113 is not loaded, not an error.
  func Status(uid int, label string) (State, error)
  func ParsePrint(out []byte) State
  ```
  `launchctl` is found with `exec.LookPath` on every call, so a test's `PATH` holds.
- Produces, in `launchdtest`:
  ```go
  type Fake struct{ /* folder */ }
  // NewFake writes a /bin/sh launchctl into t.TempDir()/bin and puts it first on PATH (t.Setenv).
  // It records each call's arguments and answers each verb from files the test sets.
  func NewFake(t testing.TB) *Fake
  func (f *Fake) Calls() []launchd.Command
  func (f *Fake) Answer(verb, out string, exit int)
  ```

- [ ] **Step 1:** Write the failing tests:
  - `TestPlistMatchesTheGoldenFile`;
  - `TestPlistEscapesPathsAndValues`: `&`, `<` and quotes in a path and an env value;
  - `TestPlistRefusesARelativeProgram`;
  - `TestPlistPassesPlutil`: skipped unless `plutil` is on `PATH`; `plutil -lint` on the rendered file;
  - `TestInstallWritesThePlistAndBootstrapsIt`: `print` answers 113; the calls are `print`, then `bootstrap gui/<uid> <path>`; the file is 0644;
  - `TestInstallBootsOutALoadedAgentFirst`;
  - `TestInstallReportsAFailedBootstrapWithLaunchctlsOutput`: `bootstrap` exits 5 with `Bootstrap failed: 5: Input/output error`;
  - `TestInstallCommandsAreWhatInstallRuns`: for loaded and not loaded, `InstallCommands` equals the fake's calls after `print`;
  - `TestUninstallBootsOutAndRemovesThePlist`, `TestUninstallWithNothingLoadedRemovesOnlyThePlist`, `TestUninstallWithNothingInstalledIsFine`;
  - `TestStatusReadsLaunchctlPrint`: canned output with `state = running`, `pid = 4242`, `program = …` and `last exit code = 75`;
  - `TestStatusOfAnUnloadedAgent`;
  - `TestNoLaunchctlIsAnError`: an empty `PATH`.
- [ ] **Step 2:** Run `go test ./lib/gateway/launchd/... -count=1`. Expected: FAIL.
- [ ] **Step 3:** Implement. Write the plist with `encoding/xml`'s `EscapeText` for every string.
- [ ] **Step 4:** Run the full suite, deplint, `GOOS=linux go vet ./...` and lint. Expected: PASS. Then `git grep -n 'launchctl' -- '*.go' ':!lib/gateway/launchd'`. Expected: only test fixtures and comments.
- [ ] **Step 5:** Commit: `launchd: write, load, unload and read wispd's launch agent`.

### Task 7a.7: wisp daemon install|uninstall|status|logs, deplint rules and docs

**Files:**
- Create: `command/daemon.go`
- Modify: `main.go` (`case "daemon": command.RunDaemon(…)`, usage and command lines), `command/complete.go` (`daemon`; `install`, `uninstall`, `status`, `logs`; `--dry-run`, `-n`, `-f`)
- Modify: `.deplint.rules.yml`, `tools/deplint/lint.go`, `DEPENDENCIES.md` (generated)
- Modify: `README.md` (Install; a "Daemon" section)
- Test: `command/daemon_test.go`, `main_test.go` (`TestUsageMatchesTheCommands`), `command/complete_test.go`, `tools/deplint/lint_test.go`

**Interfaces:**
- Produces, in `command`:
  ```go
  // RunDaemon handles `wisp daemon install [--dry-run] | uninstall | status | logs [-n N] [-f]`.
  func RunDaemon(args []string) // os.Exit(daemonMain(ctx, args, os.Stdout, os.Stderr))
  func daemonMain(ctx context.Context, args []string, stdout, stderr io.Writer) int

  // Seams the tests replace.
  var (
      selfPath = process.Self                                                     // the wisp the plist runs
      daemonUp = func(ctx context.Context, p client.Paths) (wire.Version, error) // client.Check within ProbeBudget
  )
  ```
  - **install:**
    - Refuses an agent (`isAgent()`), except with `--dry-run`. 7b moves this into the policy file.
    - Checks the socket path's length, then makes `logs/` (0700).
    - Builds the `Job`: `Program` is this `wisp`'s absolute path (`selfPath`) and `Args` is `["_daemon"]`. `Env` holds `PATH`, plus `XDG_STATE_HOME` and `WISP_TMUX_SOCKET` when set. `XDG_STATE_HOME` must go along: without it the daemon's socket would be somewhere else than the client's. Nothing else from the environment goes in, so `WISP_AGENT`, `CLAUDECODE` and `CLAUDE_*` can't leak into the daemon.
    - Then `launchd.Install`, and waits up to 2 s for `daemonUp`. It prints the build, or exits 1 with the last 20 lines of `wispd.log`.
    - `--dry-run` prints the plist and the `launchctl` commands it would run, writes nothing and runs nothing.
  - **uninstall:** refuses an agent, then `launchd.Uninstall`. It says the log and spool are kept.
  - **status:** prints:
    - the plist's path, and whether it exists;
    - launchd's state, pid and last exit, warning when launchd's program isn't this `wisp` (a moved install);
    - the daemon's answer: build, pid, uptime and socket;
    - the spool's counts;
    - when the daemon is down, the log's last 10 lines.
    
    It exits 0 when the daemon answers, else 1.
  - **logs:** the last `-n` lines (50 by default); `-f` follows by polling every 250 ms until `ctx` ends.
- Change to `.deplint.rules.yml`: `command:` adds `wire`, `client` and `gateway/launchd` (its tests import `launchdtest`, in the same unit). `apps/wispd` may import `domain-*` already, and gained `client` in Task 7a.4. Lint already fails any other app that imports a domain. The rules stay acyclic: `client` imports only `wire` and `common/*`, and only `main` imports `apps/wispd`.
- Change to `tools/deplint/lint.go`: a new check in `importProblem`. Any import of an `apps/*` unit from another unit fails with "apps are never imported; reach wispd through client". The root `main` package is the only exception: it is the binary's composition root and routes `_daemon` to `wispd.Run` (its rule gained `apps/wispd` in Task 7a.5). So `command`, `pick` and the other apps reach the daemon only through `lib/client`. Go's `internal/` rule blocks imports of `apps/wispd/internal/...` at compile time; this check also covers `apps/wispd` itself and any package added under `apps/` later.

- [ ] **Step 1:** Write the failing tests. Each `command` test sets `HOME`, `XDG_STATE_HOME` and a fake `launchctl` (`launchdtest.NewFake`) in its own temp folders, points `selfPath` at an absolute path in its temp folder, and stubs `daemonUp`:
  - `TestDaemonInstallDryRunPrintsThePlistAndCommandsAndRunsNothing`: the output has the plist and both commands; there's no plist file, and the fake recorded no calls;
  - `TestDaemonInstallWritesThePlistAndBootstrapsIt`: the plist is at `$HOME/Library/LaunchAgents/dev.wisp.daemon.plist` and its `ProgramArguments` are `selfPath` and `_daemon`; `logs/` is 0700; the fake saw `bootstrap`;
  - `TestDaemonInstallReplacesALoadedAgent`;
  - `TestDaemonInstallCarriesTheStateFolderPathAndTmuxSocket`: with `WISP_AGENT`, `CLAUDECODE` and `CLAUDE_CONFIG_DIR` set, none of them reaches the plist;
  - `TestDaemonInstallRefusesAnAgentButNotItsDryRun`;
  - `TestDaemonInstallShowsTheLogWhenTheDaemonDoesntAnswer`: `daemonUp` returns `ErrDown`; exit 1, with the log's tail;
  - `TestDaemonUninstallBootsOutAndRemovesThePlist`, `TestDaemonUninstallWithNothingInstalledIsFine`;
  - `TestDaemonStatusReportsAnAnsweringDaemon` (exit 0), `TestDaemonStatusReportsADownDaemonWithTheLogTail` (exit 1), `TestDaemonStatusCountsTheSpool`, `TestDaemonStatusWarnsWhenLaunchdRunsAnotherProgram`;
  - `TestDaemonStatusAgainstARealDaemon`: no `daemonUp` stub; the test-built `wisp` (`builtWisp`), started by the test as `wisp _daemon`, answers; then SIGTERM to its pid;
  - `TestDaemonLogsPrintsTheLastLines`, `TestDaemonLogsFollowsUntilCancelled`;
  - `TestUsageMatchesTheCommands` gains `"  wisp daemon install [--dry-run] | uninstall | status | logs [-n N] [-f]\n"`; `TestCompleteOffersCommandsThenNames` sees `daemon`;
  - deplint: `TestNothingImportsAnApp`: `command` importing `wisp/apps/wispd`, `command` importing `wisp/apps/wispd/internal/server`, and `apps/cli` importing `wisp/apps/wispd` each fail with the new reason. The root package `wisp` importing `wisp/apps/wispd` passes, and so does `command` importing `wisp/lib/client`.
- [ ] **Step 2:** Run `go test . ./command ./tools/deplint -run 'Daemon|Usage|Complete|NothingImportsAnApp' -count=1`. Expected: FAIL.
- [ ] **Step 3:** Implement. Change the rules, then run `go run ./tools/deplint diagram`. Expected: `DEPENDENCIES.md` gains `command --> client`, `command --> wire` and `command --> gateway/launchd`, and no domain README changes.
- [ ] **Step 4:** Update `README.md`:
  - A short "Daemon" section: `wisp daemon install|uninstall|status|logs`, the files it keeps, and that in this build it answers only health and version. Hooks don't use it yet, so installing it is optional.
  - `curl --unix-socket ~/.local/state/wisp/wispd.sock http://wispd/v1/version` to check it by hand.
- [ ] **Step 5:** Run the full suite, deplint (lint and diagram, then `git diff --exit-code -- '*.deplint.rules.yml' '*/README.md'`), `GOOS=linux go vet ./...` and lint. Expected: PASS. Then `git diff --stat arch/lib-layout -- lib/domain-* lib/gateway/sqlite lib/common/qid command/status.go command/rename.go command/migrate.go command/task.go command/remove.go command/setup.go command/actor.go pick taskhook`. Expected: empty.
- [ ] **Step 6:** Commit: `daemon: wisp daemon install, uninstall, status and logs`.

  The PR body says:
  - what 7a does and doesn't do ("Left for 7b");
  - that installing is optional;
  - the owner's own steps after merging: build `wisp` as before, `wisp daemon install`, `wisp daemon status`, and the `curl` line. The builder runs none of them against the real `HOME`;
  - how to roll back: `wisp daemon uninstall`, which leaves the database untouched, since 7a has no migration.
