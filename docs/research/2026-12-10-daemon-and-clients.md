# A daemon with thin clients: how other tools do it, and a design for wispd

Date: 2026-12-10. Read the source and the projects' own docs for tmux, Bazel's client and server, the Gradle daemon, watchman, gpg-agent, ssh-agent, sccache, nix-daemon, Docker (daemon events and the CLI's version negotiation), Colima, tailscaled with its CLI, and atuin's daemon. starship, direnv and zoxide were read for their latency budgets. The goal is a design for `wispd`, a long-running wisp process that owns the SQLite database, the flow journal, notifications, cleanup, status checks and backups, with the CLI, the Claude Code hooks and the picker as clients.

Companion notes: [Journals for resumable flows](2026-12-10-journals-for-resumable-flows.md), [A map of wisp as it is today](2026-12-09-wisp-domain-map.md), [How large Go CLIs are layered](2026-12-09-go-cli-layering.md).

## Question

The decision is made: wisp gets a daemon, and everything else talks to it over a local socket. Five things are open:

1. How is the daemon started, how does a client find it, and how does it notice a stale or crashed one?
2. What happens when the wisp binary is replaced while the daemon runs, and how does work in progress survive a restart?
3. Which transport and API style fits a Go CLI on macOS?
4. How does the picker follow changes without polling and without missing any?
5. What does a Claude Code hook do when the daemon is down or slow? It must answer in milliseconds and must never block or fail an agent.

## Terms

Each term is defined once here and used with this meaning below.

- **Daemon**: the long-running process (`wispd`). **Client**: any short or long process that talks to it (`wisp add`, a hook, the picker, `wisp status-line`).
- **Autostart**: a client starts the daemon itself when it finds none, as tmux does. The opposite is a **service manager** start, where launchd starts it at login.
- **Socket file**: the Unix domain socket's path on disk. A **stale socket** is a socket file with no process listening: connecting gives `ECONNREFUSED`.
- **Instance lock**: an `flock` the daemon holds on a file for its whole life. The kernel drops it when the process dies, however it dies.
- **Build**: the exact binary version (release plus commit). **API version**: an integer for the wire format, bumped only on incompatible changes.
- **Drain**: the daemon stops taking new work, lets work in progress reach a safe point, then exits.
- **Snapshot**: the full current state a subscriber starts from. **Delta**: one change after it. **Sequence number**: a counter on each delta. **Epoch**: an ID for one daemon process's lifetime, so a sequence number from an earlier process is never mistaken for one from this process.
- **Spool**: a folder where a client leaves work for the daemon when it can't reach it. The daemon **ingests** it later.
- **Idempotency key**: a unique ID on a request, so a request delivered twice is applied once.
- **Peer credentials**: the user ID and process ID of the process at the other end of a Unix socket, which the kernel reports.
- **Inline mode**: the daemon's code running inside the client process, for when no daemon can run.

## Method

Shallow clones (Bazel, Gradle, Moby and Nix sparse), read as data and never built or run. Links are pinned to the commit read.

| Project | Why it's here | Commit |
|---|---|---|
| [tmux/tmux](https://github.com/tmux/tmux/tree/266b9517f2f611b11e7e8c9dbbbd9913ae3586fd) | Client starts the server on demand; protocol version; control mode | `266b951` |
| [tailscale/tailscale](https://github.com/tailscale/tailscale/tree/e5d2d6db71338a1c600b68658c281e4ee1f39adc) | Go daemon and CLI; LocalAPI over a Unix socket; the IPN bus | `e5d2d6d` |
| [bazelbuild/bazel](https://github.com/bazelbuild/bazel/tree/772e08e10c5c36ffbb2f79fe3f106a81559607b6) | Client starts the server; version and startup-option checks; gRPC | `772e08e` |
| [gradle/gradle](https://github.com/gradle/gradle/tree/63acc5b0a6b695bb3086d422b57d51f43b0b4305) | Daemon compatibility, several daemons, idle expiry | `63acc5b` |
| [facebook/watchman](https://github.com/facebook/watchman/tree/2042e792066157f539e4481712b1119e87dd29af) | Autostart through launchd on macOS; subscriptions with clocks | `2042e79` |
| [gpg/gnupg](https://github.com/gpg/gnupg/tree/6e43bd7e53f600b0ec5f1398aa304668cf3bb26d) | gpg-agent autostart, version warning, socket self-check | `6e43bd7` |
| [openssh/openssh-portable](https://github.com/openssh/openssh-portable/tree/0b7ebf7749a68badb2ef4f85ee7d645780d9ef2d) | ssh-agent peer check and parent watch | `0b7ebf7` |
| [mozilla/sccache](https://github.com/mozilla/sccache/tree/29f0f592d14141de0a11afea48c61ede4fd2f33f) | Re-exec as a server, startup notification, local fallback | `29f0f59` |
| [NixOS/nix](https://github.com/NixOS/nix/tree/8d53aae8b331c37b217fa7ca683c1afed530080d) | Daemon or in-process store, chosen per call; launchd plist | `8d53aae` |
| [moby/moby](https://github.com/moby/moby/tree/715acecd6f7e80c326035557d7047f2e27cb5db4) | Daemon events: buffered history plus live stream | `715acec` |
| [docker/cli](https://github.com/docker/cli/tree/5e7b585d539ef4051491c48628f5f02a659209b5) | API version negotiation; message when the daemon is down | `5e7b585` |
| [abiosoft/colima](https://github.com/abiosoft/colima/tree/49dfe87aecc1645905d0fb8a0e43ce29e12138f6) | Go daemon via `go-daemon`, pidfile and `kill -0` | `49dfe87` |
| [atuinsh/atuin](https://github.com/atuinsh/atuin/tree/b70da94afc964258bd20ae7d7d8ba9de7a9ab489) | Shell hooks talking to a daemon, launchd agent, build matching, local fallback | `b70da94` |
| [starship](https://github.com/starship/starship/tree/c00f8dc51a7b185c770e8cefa5296b3ba588e38b), [direnv](https://github.com/direnv/direnv/tree/3d0b4ae1ed83064a10ada052949596e7463a8768), [zoxide](https://github.com/ajeetdsouza/zoxide/tree/155acd3c836306a662b02983e4b77bcfe3a5e9dd) | Prompt and shell-hook latency budgets, no daemon | `c00f8dc`, `3d0b4ae`, `155acd3` |
| wisp (private, `yfarge/wisp`) | Today's hook handlers and picker | `1e4fc40` |

Not read: Docker Desktop and OrbStack (closed source), the Gradle daemon's Java server side beyond the client and protocol modules. Claude Code's [hooks reference](https://code.claude.com/docs/en/hooks) was read for hook timeouts and failure handling.

**Measured here** (Apple Silicon, macOS, Go 1.27.3, a throwaway program in the scratchpad):

| Operation | p50 | p99 |
|---|---|---|
| New Unix socket connection plus one HTTP POST and reply, in one process | 76 µs | 243 µs |
| Dial a socket file that doesn't exist (`ENOENT`) | 2.6 µs | 18 µs |
| Dial a stale socket (`ECONNREFUSED`) | 2.4 µs | 5.4 µs |
| Append 600 bytes to an open file | 2.2 µs | 16 µs |
| Append 600 bytes and `f.Sync()` (on macOS Go issues `F_FULLFSYNC`) | 4.0 ms | 9.0 ms |
| Whole client process: start a Go binary, dial, POST, exit (wall time) | 3.5 ms | 3.8 ms (p90) |

So for a hook the cost is starting the process, not the socket. A daemon round trip adds well under a millisecond. An `fsync` adds four.

## Summary

**Starting and finding the daemon.** Most user-level tools start their daemon from the client, on demand: tmux, Bazel, Gradle, watchman (on Linux), gpg-agent, sccache and atuin. System-wide daemons (nix-daemon, tailscaled, Docker) are started by launchd or systemd. watchman and atuin do both on macOS: a client installs or kicks a launchd agent, and falls back to starting the process itself. The client always tries to connect first, and treats `ECONNREFUSED` or `ENOENT` as "not running". Every careful one then takes a start lock and tries to connect once more before starting anything, because another client may have started it in between ([tmux](https://github.com/tmux/tmux/blob/266b9517f2f611b11e7e8c9dbbbd9913ae3586fd/client.c#L121-L168)). Single instance comes from an `flock` the daemon holds (watchman, atuin, sccache) rather than from trusting a PID in a file. Bazel spends a long comment explaining why its PID file is "a little precarious".

**Version skew.** Three answers. Hard match: tmux refuses with "protocol version mismatch", atuin's daemon refuses any request from another build, Bazel and Gradle replace or ignore a daemon of another version. Negotiation: Docker's client asks the daemon's API version and downgrades. Warning only: tailscale and gpg-agent print a warning and carry on. The tools that autostart (Bazel, atuin) also replace the outdated daemon themselves, and atuin won't replace a daemon newer than the client.

**Transport.** HTTP over a Unix socket is the common choice for Go and for anything with streaming: tailscale's LocalAPI and Docker. Bazel uses gRPC on localhost TCP with a cookie, Gradle uses TCP with a token, atuin uses gRPC over a Unix socket, tmux and watchman use their own framing. For a Go CLI with no protobuf toolchain today, HTTP/1.1 with JSON over a Unix socket is the fit: standard library only, streaming through `http.Flusher`, and `curl --unix-socket` for debugging.

**Subscriptions.** tailscale's `WatchIPNBus` sends one initial message with the current state, built under the same lock that registers the watcher, "so nothing can slip onto the channel ahead of it", then deltas. Docker's `Subscribe` does the same with its last 256 events. watchman's clocks name the daemon process, so a client holding a clock from before a restart gets a "fresh instance" result instead of a wrong delta. Every one of them bounds the queue per subscriber and cuts off or suspends a subscriber that falls behind.

**When the daemon is down.** Fail fast (Docker: "Is the docker daemon running?"), autostart and wait (Bazel, Gradle, gpg-agent, watchman, atuin's CLI), or do the work in-process (nix chooses the local store or the daemon per call; sccache with `SCCACHE_IGNORE_SERVER_IO_ERROR=1` compiles locally; atuin's shell hook writes the history row to the local database when the daemon can't take it). Hooks on hot paths never wait long: atuin's local timeout is 2 s plus boot, starship gives external commands 500 ms, direnv warns after 5 s.

**The design for wisp in one paragraph.** `wispd` is the same `wisp` binary run as `wisp _daemon`, so the daemon and its clients are replaced together. Any client may start it: the CLI and picker start it and wait up to 2 s; hooks and `wisp status-line` start it without waiting. An optional `wisp daemon install` adds a launchd agent for login start and crash restart. One instance is enforced by an `flock` on `~/.local/state/wisp/wispd.lock`. The socket is `~/.local/state/wisp/wispd.sock`, mode 0600 in a 0700 folder, and the daemon checks peer credentials. The API is HTTP/1.1 and JSON over that socket, under `/v1/`, with the build and API version in headers on every request and reply. The picker calls `GET /v1/watch`, gets a snapshot tagged with an epoch and sequence number, then deltas. The daemon drains and exits when its binary changes. Flows in flight stop at a step boundary, and the next daemon resumes them from the journal. A Claude Code hook gives the daemon 30 ms. If that fails it writes the event as one file into a spool folder (about 0.1 ms, no `fsync`), starts the daemon without waiting, and exits 0. The daemon ingests the spool on start, skips duplicates by idempotency key, and orders events by the time the hook saw them. In the layering, `wispd` is another app beside the CLI, hooks and picker. It is the only app that imports domain-orchestration. The others import only the wire types, the client and the spool.

## 1. Starting, finding and stopping the daemon

### tmux: the client starts the server, and the server exits when empty

**Finding it.** The socket lives in `$TMUX_TMPDIR` or `/tmp`, in a folder `tmux-<uid>` made with mode 0700 ([tmux.h L94-97](https://github.com/tmux/tmux/blob/266b9517f2f611b11e7e8c9dbbbd9913ae3586fd/tmux.h#L94-L97)). The client refuses the folder if another user owns it or if others have any permission on it: "directory %s has unsafe permissions" ([tmux.c L269-290](https://github.com/tmux/tmux/blob/266b9517f2f611b11e7e8c9dbbbd9913ae3586fd/tmux.c#L269-L290)).

**Starting it.** [`client_connect`](https://github.com/tmux/tmux/blob/266b9517f2f611b11e7e8c9dbbbd9913ae3586fd/client.c#L104-L185) connects. On `ECONNREFUSED` or `ENOENT` it takes an `flock` on `<socket>.lock`, and then always tries to connect once more, "because another client could have taken the lock, started the server and released the lock between our connect() and flock()". Only if that also fails does it unlink the stale socket and call `server_start`. The server is a fork, then `daemon(1, 0)` ([proc.c L375-396](https://github.com/tmux/tmux/blob/266b9517f2f611b11e7e8c9dbbbd9913ae3586fd/proc.c#L375-L396)). The client keeps one end of a socketpair, so its first connection needs no socket file at all.

**Stopping it.** The option `exit-empty` ("Whether the server should exit if there are no sessions") defaults to on ([options-table.c L474-479](https://github.com/tmux/tmux/blob/266b9517f2f611b11e7e8c9dbbbd9913ae3586fd/options-table.c#L474-L479)), checked in [`server_loop`](https://github.com/tmux/tmux/blob/266b9517f2f611b11e7e8c9dbbbd9913ae3586fd/server.c#L272-L300). `SIGUSR1` makes the server create its socket again, for when someone deleted it ([server.c L456-466](https://github.com/tmux/tmux/blob/266b9517f2f611b11e7e8c9dbbbd9913ae3586fd/server.c#L456-L466)).

**Who may connect.** The server reads each peer's user ID with `getpeereid` ([proc.c L331](https://github.com/tmux/tmux/blob/266b9517f2f611b11e7e8c9dbbbd9913ae3586fd/proc.c#L331)) and checks it against an access list that starts with root and the owner ([server-acl.c L112-119](https://github.com/tmux/tmux/blob/266b9517f2f611b11e7e8c9dbbbd9913ae3586fd/server-acl.c#L112-L119)).

### Bazel: the client starts the server and checks it every time

[docs/run/client-server.mdx L7-76](https://github.com/bazelbuild/bazel/blob/772e08e10c5c36ffbb2f79fe3f106a81559607b6/docs/run/client-server.mdx#L7-L76): "If the client cannot find a running server instance, it starts a new one." The server "will stop after a period of inactivity (3 hours, by default…`--max_idle_secs`)" ([startup_options.cc L126](https://github.com/bazelbuild/bazel/blob/772e08e10c5c36ffbb2f79fe3f106a81559607b6/src/main/cpp/startup_options.cc#L126)). One server per output base, so one per workspace and user.

A long comment in [blaze.cc L99-180](https://github.com/bazelbuild/bazel/blob/772e08e10c5c36ffbb2f79fe3f106a81559607b6/src/main/cpp/blaze.cc#L99-L180) describes the whole protocol:

- The client locks the install base (shared) and the output base (exclusive) with `fcntl`.
- It connects, and kills the server if it is the wrong version, has different startup options, or the user asked for batch mode.
- "The client-side locks are released after the command has been sent; since the server may outlive the client, it must implement its own locking anyway."
- The PID file is "a little precarious". The server deletes it in a shutdown hook, after it stopped listening, so a new client may already have written a new one. "When the client starts up a new server, it reads the contents of the PID file and kills the process indicated in it (it could do with a bit more care, since PIDs can be reused, but for now, we just believe the PID file)."

[`ConnectOrDie`](https://github.com/bazelbuild/bazel/blob/772e08e10c5c36ffbb2f79fe3f106a81559607b6/src/main/cpp/blaze.cc#L449-L503) tries every 100 ms, prints "still trying to connect to local … server" at most every 10 seconds, and if the new server process has died, prints "Server crashed during startup. Now printing <log>" and the log itself. [`EnsurePreviousServerProcessTerminated`](https://github.com/bazelbuild/bazel/blob/772e08e10c5c36ffbb2f79fe3f106a81559607b6/src/main/cpp/blaze.cc#L505-L526) kills a server that has a PID file but doesn't answer.

### Gradle: several daemons, chosen by compatibility

The client looks in a registry (`~/.gradle/daemon/<version>/registry.bin`, [gradle_daemon.adoc L266-273](https://github.com/gradle/gradle/blob/63acc5b0a6b695bb3086d422b57d51f43b0b4305/platforms/documentation/docs/src/docs/userguide/reference/runtime-configuration/gradle_daemon.adoc#L266-L273)) for an idle, compatible daemon, then a cancelled one, and starts a new one if none fits ([DefaultDaemonConnector L121-140](https://github.com/gradle/gradle/blob/63acc5b0a6b695bb3086d422b57d51f43b0b4305/platforms/core-runtime/client-services/src/main/java/org/gradle/launcher/daemon/client/DefaultDaemonConnector.java#L121-L140)). Each registry entry holds an address and a token ([DaemonInfo L44-46](https://github.com/gradle/gradle/blob/63acc5b0a6b695bb3086d422b57d51f43b0b4305/platforms/core-runtime/daemon-protocol/src/main/java/org/gradle/launcher/daemon/registry/DaemonInfo.java#L44-L46)). Daemons stop when "Available system memory is low" or after being "idle for 3 hours" ([L199-202](https://github.com/gradle/gradle/blob/63acc5b0a6b695bb3086d422b57d51f43b0b4305/platforms/documentation/docs/src/docs/userguide/reference/runtime-configuration/gradle_daemon.adoc#L199-L202); `DEFAULT_IDLE_TIMEOUT = 3 * 60 * 60 * 1000` in [DaemonParameters L43](https://github.com/gradle/gradle/blob/63acc5b0a6b695bb3086d422b57d51f43b0b4305/platforms/core-runtime/client-services/src/main/java/org/gradle/launcher/daemon/configuration/DaemonParameters.java#L43)). The cost the docs warn about: mismatched JVMs "can lead to multiple daemons being started, increasing memory usage unnecessarily".

### watchman: autostart, through launchd on macOS

[main.cpp L900-950](https://github.com/facebook/watchman/blob/2042e792066157f539e4481712b1119e87dd29af/watchman/main.cpp#L900-L950): the client runs the command; on `ECONNREFUSED` or `ENOENT` it spawns the service, then retries the command up to 10 times from 10 ms, doubling, "about 10 seconds total". A spawn that fails to get the lock is not an error: "it's possible another daemon is still shutting down… Alternatively, another daemon is starting up".

How it spawns depends on the platform ([L823-858](https://github.com/facebook/watchman/blob/2042e792066157f539e4481712b1119e87dd29af/watchman/main.cpp#L823-L858)). On macOS, [`spawn_via_launchd`](https://github.com/facebook/watchman/blob/2042e792066157f539e4481712b1119e87dd29af/watchman/main.cpp#L430-L563) writes `~/Library/LaunchAgents/com.github.facebook.watchman.plist` (unloading and deleting any old one, "as it is likely wrong"), with `--foreground`, explicit `--sockname`, `--pidfile` and `--logfile`, `KeepAlive` on crash, `RunAtLoad`, and the client's `PATH` copied in, then runs `launchctl load`. If launchctl fails ("Most likely cause is 'headless' operation with no GUI context") it falls back to a double fork with `setsid` ([L265-305](https://github.com/facebook/watchman/blob/2042e792066157f539e4481712b1119e87dd29af/watchman/main.cpp#L265-L305)). On failure inside tmux it prints a hint to run `watchman version` once outside tmux, so the launchd registration happens in the right session ([L960-985](https://github.com/facebook/watchman/blob/2042e792066157f539e4481712b1119e87dd29af/watchman/main.cpp#L960-L985)).

**Single instance.** The PID file is locked with `flock(LOCK_EX|LOCK_NB)` before daemonizing, "so that errors can be detected and returned (for logging) before we drop stderr" ([ProcessLock.cpp L40-68](https://github.com/facebook/watchman/blob/2042e792066157f539e4481712b1119e87dd29af/watchman/ProcessLock.cpp#L40-L68)).

**Where.** The socket moved from `<TMPDIR>/.watchman.<USER>` to a state folder because "some environments randomize the `<TMPDIR>` location and this made it difficult for clients to locate the Watchman service" ([cli-options.md L36-53](https://github.com/facebook/watchman/blob/2042e792066157f539e4481712b1119e87dd29af/website/docs/cli-options.md#L36-L53)).

**Self-check.** The server periodically connects to its own socket and asks for its PID: "if we don't get an answer, or get a reply from someone else, we know things are bad; someone removed our socket file or there was some kind of race condition that resulted in multiple instances starting up" ([SanityCheck.cpp L123-129](https://github.com/facebook/watchman/blob/2042e792066157f539e4481712b1119e87dd29af/watchman/SanityCheck.cpp#L123-L129)).

### gpg-agent and ssh-agent

**gpg-agent** is started by whichever GnuPG tool needs it. [`start_new_gpg_agent`](https://github.com/gpg/gnupg/blob/6e43bd7e53f600b0ec5f1398aa304668cf3bb26d/common/asshelp.c#L462-L600) connects; on failure, with autostart on, it takes a spawn lock (a dotlock), spawns the agent detached, and [`wait_for_sock`](https://github.com/gpg/gnupg/blob/6e43bd7e53f600b0ec5f1398aa304668cf3bb26d/common/asshelp.c#L329-L375) prints "waiting for the agent to come up ... (%ds)" for up to `SECS_TO_WAIT_FOR_AGENT` (8 s, [L56](https://github.com/gpg/gnupg/blob/6e43bd7e53f600b0ec5f1398aa304668cf3bb26d/common/asshelp.c#L56)). The socket goes in `/run/user/<uid>/gnupg` when that exists, else the home folder ([homedir.c L1230-1247](https://github.com/gpg/gnupg/blob/6e43bd7e53f600b0ec5f1398aa304668cf3bb26d/common/homedir.c#L1230-L1247)); on macOS that means `~/.gnupg`. The agent exits when its socket is removed (inotify where available), and otherwise checks its own socket every 60 s, `CHECK_OWN_SOCKET_INTERVAL` ([gpg-agent.c L350-356](https://github.com/gpg/gnupg/blob/6e43bd7e53f600b0ec5f1398aa304668cf3bb26d/agent/gpg-agent.c#L350-L356), [L3073-3101](https://github.com/gpg/gnupg/blob/6e43bd7e53f600b0ec5f1398aa304668cf3bb26d/agent/gpg-agent.c#L3073-L3101)). `gpgconf --kill all` stops it.

**ssh-agent** is started by launchd on macOS or by the user's shell. It rejects any peer whose effective user ID isn't its own or root: "uid mismatch: peer euid %u != uid %u" ([ssh-agent.c L2102-2112](https://github.com/openssh/openssh-portable/blob/0b7ebf7749a68badb2ef4f85ee7d645780d9ef2d/ssh-agent.c#L2102-L2112)). Started with a command, it exits when its parent dies: "If our parent has exited then getppid() will return (pid_t)1" ([L2335-2346](https://github.com/openssh/openssh-portable/blob/0b7ebf7749a68badb2ef4f85ee7d645780d9ef2d/ssh-agent.c#L2335-L2346)). Its default socket folder is now `~/.ssh/agent` ([pathnames.h L75](https://github.com/openssh/openssh-portable/blob/0b7ebf7749a68badb2ef4f85ee7d645780d9ef2d/pathnames.h#L75)), and it cleans stale sockets there.

### sccache: re-exec as the server, and a startup handshake

The closest model for Go, which can't `fork` safely. [`run_server_process`](https://github.com/mozilla/sccache/blob/29f0f592d14141de0a11afea48c61ede4fd2f33f/src/commands.rs#L94-L136) is documented as "Re-execute the current executable as a background server, and wait for it to start up". The client binds a temporary Unix socket first ("the socket must be bound before spawning `_child` below to avoid a race"), then runs itself with `SCCACHE_START_SERVER=1` and `SCCACHE_STARTUP_NOTIFY=<that socket>`. The server writes one status message there: `Ok { addr }`, `AddrInUse`, `TimedOut` or `Err { reason }`. The client waits up to 10 s ([L52-55](https://github.com/mozilla/sccache/blob/29f0f592d14141de0a11afea48c61ede4fd2f33f/src/commands.rs#L52-L55)). `AddrInUse` means "possible parallel server bootstraps, retrying" ([`connect_or_start_server`, L316-354](https://github.com/mozilla/sccache/blob/29f0f592d14141de0a11afea48c61ede4fd2f33f/src/commands.rs#L316-L354)). The server takes a `.lock` file beside its Unix socket and "Keep[s] the lock inode so that it also serializes startup after a crash" ([server.rs L100-120](https://github.com/mozilla/sccache/blob/29f0f592d14141de0a11afea48c61ede4fd2f33f/src/server.rs#L100-L120)). It exits after 600 s idle, `SCCACHE_IDLE_TIMEOUT` ([L78](https://github.com/mozilla/sccache/blob/29f0f592d14141de0a11afea48c61ede4fd2f33f/src/server.rs#L78), [L160-172](https://github.com/mozilla/sccache/blob/29f0f592d14141de0a11afea48c61ede4fd2f33f/src/server.rs#L160-L172)).

### System services: nix-daemon, Docker, tailscaled

nix-daemon is a launchd daemon with `KeepAlive` and `RunAtLoad`, logging to `/var/log/nix-daemon.log` ([org.nixos.nix-daemon.plist.in](https://github.com/NixOS/nix/blob/8d53aae8b331c37b217fa7ca683c1afed530080d/misc/launchd/org.nixos.nix-daemon.plist.in)). tailscaled on macOS (the open-source build) installs `/Library/LaunchDaemons/com.tailscale.tailscaled.plist` with only `RunAtLoad` ([install_darwin.go L28-50](https://github.com/tailscale/tailscale/blob/e5d2d6db71338a1c600b68658c281e4ee1f39adc/cmd/tailscaled/install_darwin.go#L28-L50)), and listens on `/var/run/tailscaled.socket` ([paths.go L55-61](https://github.com/tailscale/tailscale/blob/e5d2d6db71338a1c600b68658c281e4ee1f39adc/paths/paths.go#L55-L61)).

tailscale's socket helper has two details worth copying:

- [`listen`](https://github.com/tailscale/tailscale/blob/e5d2d6db71338a1c600b68658c281e4ee1f39adc/safesocket/unixsocket.go#L24-L70) dials the path first. If something answers it refuses ("address already in use", and under launchd it names the `launchctl stop` command), otherwise it removes the stale file and listens. Its own comment admits the race: "A 'proper' daemon usually uses a dance involving pidfiles to first ensure that no other instances of itself are running".
- The client's [`ConnectContext`](https://github.com/tailscale/tailscale/blob/e5d2d6db71338a1c600b68658c281e4ee1f39adc/safesocket/safesocket.go#L40-L77) retries every 250 ms, but only during the client's own first 2 to 5 seconds, for scripts that run `tailscaled & tailscale up`.

tailscaled listens before its backend is ready. Requests wait in [`awaitBackend`](https://github.com/tailscale/tailscale/blob/e5d2d6db71338a1c600b68658c281e4ee1f39adc/ipn/ipnserver/server.go#L99-L118), and only `/server-status` answers right away ([L151-175](https://github.com/tailscale/tailscale/blob/e5d2d6db71338a1c600b68658c281e4ee1f39adc/ipn/ipnserver/server.go#L151-L175)). It shuts down on `SIGINT` or `SIGTERM` by cancelling one context, ignores `SIGPIPE` "when CLIs disconnect" ([tailscaled.go L644-690](https://github.com/tailscale/tailscale/blob/e5d2d6db71338a1c600b68658c281e4ee1f39adc/cmd/tailscaled/tailscaled.go#L644-L690)), and ties every HTTP request's context to that one through `BaseContext` ([server.go L503-551](https://github.com/tailscale/tailscale/blob/e5d2d6db71338a1c600b68658c281e4ee1f39adc/ipn/ipnserver/server.go#L503-L551)).

### Colima: Go, pidfile, `kill -0`

Colima starts helper daemons by running itself as `colima daemon start <profile>` ([daemon.go L93-135](https://github.com/abiosoft/colima/blob/49dfe87aecc1645905d0fb8a0e43ce29e12138f6/daemon/daemon.go#L93-L135)). The child daemonizes with `sevlyar/go-daemon`'s `Reborn`, which re-executes the binary, writes a pidfile and redirects logs ([cmd/daemon/daemon.go L30-50](https://github.com/abiosoft/colima/blob/49dfe87aecc1645905d0fb8a0e43ce29e12138f6/cmd/daemon/daemon.go#L30-L50)). Its liveness check reads the pidfile and sends signal 0 ([L110-135](https://github.com/abiosoft/colima/blob/49dfe87aecc1645905d0fb8a0e43ce29e12138f6/cmd/daemon/daemon.go#L110-L135)), which is fooled by a reused PID. `Start` always calls `Stop` first.

### atuin: shell hooks, a daemon, and launchd on macOS

atuin is the closest relative of wisp's hooks: a shell hook (`atuin history start` and `end`) runs on every command and talks to a daemon. Its service module covers almost every case in this note.

- **Pidfile with an flock.** "The Atuin daemon creates a pidfile and holds a lock on the pidfile while it's running; this prevents two daemons from running at the same time." The pidfile holds the PID, the version and the socket path as JSON, and a separate short-lived `.lock` file guards reads and writes of it ([pidfile.rs L1-29](https://github.com/atuinsh/atuin/blob/b70da94afc964258bd20ae7d7d8ba9de7a9ab489/crates/atuin-daemon/src/service/pidfile.rs#L1-L29)).
- **Find or spawn** ([mod.rs L173-216](https://github.com/atuinsh/atuin/blob/b70da94afc964258bd20ae7d7d8ba9de7a9ab489/crates/atuin-daemon/src/service/mod.rs#L173-L216)): take the startup lock; look for the daemon; if none answers but the pidfile is locked, the daemon is booting and is waited for ("launching another would only wait for it to exit", L218-223); if it's this client's build, use it; if it's newer, leave it and report "daemon is newer than this client; leaving it running"; if it's older, replace it; if the socket accepts but never answers and nobody holds the pidfile, evict it.
- **Timeouts.** A client waits `local_timeout` (default 2 s, at least 500 ms) plus 2 s for boot ([mod.rs L419-429](https://github.com/atuinsh/atuin/blob/b70da94afc964258bd20ae7d7d8ba9de7a9ab489/crates/atuin-daemon/src/service/mod.rs#L419-L429); [settings.rs L1766](https://github.com/atuinsh/atuin/blob/b70da94afc964258bd20ae7d7d8ba9de7a9ab489/crates/atuin-client/src/settings.rs#L1766)). Autostart is off by default (L1787).
- **launchd.** The agent runs in the user's `gui/<uid>` domain; "launchd starts the agent at login and again if it crashes". It binds its own socket on purpose: letting launchd manage the socket "causes it to create the socket's parent directory as root" ([launchd/macos.rs L35-42](https://github.com/atuinsh/atuin/blob/b70da94afc964258bd20ae7d7d8ba9de7a9ab489/crates/atuin-daemon/src/service/backend/launchd/macos.rs#L35-L42)). A restart goes through `launchctl kickstart -k`. Without launchd, the backend forks a detached process from the client.
- **Socket path.** `$TMPDIR/atuin-$UID/atuin.sock` by default, with five older locations still searched ([settings/daemon.rs L83-98](https://github.com/atuinsh/atuin/blob/b70da94afc964258bd20ae7d7d8ba9de7a9ab489/crates/atuin-client/src/settings/daemon.rs#L83-L98)).

### Go specifics

- **No fork.** Go can't `fork` without `exec`, so `daemon(3)` and the double fork are out. What works: re-execute `os.Executable()` with `exec.Cmd` and `SysProcAttr{Setsid: true}`, as sccache and Colima do, and as wisp already does for `_notify` and `_purge` (`command/status.go:291-298`). `go-daemon` wraps the same thing and adds little.
- **Readiness.** Pass the child a pipe through `cmd.ExtraFiles` (it arrives as fd 3). The child writes one line once it listens, and the parent reads with a deadline. This is sccache's startup notification without a second socket.
- **Single instance.** `syscall.Flock(fd, LOCK_EX|LOCK_NB)` on a lock file, held by the daemon's open file for its whole life. wisp already uses this for setup and the trash (`setup/setup.go:256`, `worktree/trash.go:124`).
- **Peer credentials on macOS.** `unix.GetsockoptXucred(fd, unix.SOL_LOCAL, unix.LOCAL_PEERCRED)` gives the user ID, and `LOCAL_PEERPID` the PID (`golang.org/x/sys/unix`). tailscale reads both through its `peercred` package ([ipnauth_unix_creds.go L18-31](https://github.com/tailscale/tailscale/blob/e5d2d6db71338a1c600b68658c281e4ee1f39adc/ipn/ipnauth/ipnauth_unix_creds.go#L18-L31)), once per connection, in `ConnContext` ([actor.go L42-70](https://github.com/tailscale/tailscale/blob/e5d2d6db71338a1c600b68658c281e4ee1f39adc/ipn/ipnserver/actor.go#L42-L70)).
- **Graceful shutdown.** `signal.NotifyContext` for `SIGTERM` and `SIGINT`, then `http.Server.Shutdown`. `Shutdown` waits for connections to go idle, and a streaming watch never does, so the watch handlers must end when the server's context ends. tailscale gets this by deriving every request context from the server's through `BaseContext`.
- **Package shape (tailscale).** `cmd/tailscale` is the CLI and imports `client/local`, the LocalAPI client, plus the `ipn` value types. `cmd/tailscaled` is the composition root: it builds `ipnlocal.LocalBackend` ("the heart of the Tailscale node agent"), wraps it in `ipnserver` (the HTTP server, peer identity, one backend), which routes `/localapi/` to `localapi` handlers. The CLI's dependency list, checked into the repo, contains none of `ipnlocal`, `ipnserver` or `localapi` ([cmd/tailscale/depaware.txt](https://github.com/tailscale/tailscale/blob/e5d2d6db71338a1c600b68658c281e4ee1f39adc/cmd/tailscale/depaware.txt)), and a test fails if that list changes.

## 2. Version skew and upgrades

**tmux: one integer, hard failure.** `PROTOCOL_VERSION 8` ([tmux-protocol.h L23](https://github.com/tmux/tmux/blob/266b9517f2f611b11e7e8c9dbbbd9913ae3586fd/tmux-protocol.h#L23)) rides in every message header. A peer with another version gets `MSG_VERSION` and is marked bad ([proc.c L134-147](https://github.com/tmux/tmux/blob/266b9517f2f611b11e7e8c9dbbbd9913ae3586fd/proc.c#L134-L147)), and the client prints "protocol version mismatch (client %d, server %u)" and exits ([client.c L664-672](https://github.com/tmux/tmux/blob/266b9517f2f611b11e7e8c9dbbbd9913ae3586fd/client.c#L664-L672)). The running server is never replaced: the user's sessions live in it. Users run the old binary or kill the server.

**Bazel: replace on any difference.** [`EnsureCorrectRunningVersion`](https://github.com/bazelbuild/bazel/blob/772e08e10c5c36ffbb2f79fe3f106a81559607b6/src/main/cpp/blaze.cc#L732-L760) compares the output base's `install` symlink with the client's install base and kills the server if they differ ("Killing running server because it is using another version"). [`KillRunningServerIfDifferentStartupOptions`](https://github.com/bazelbuild/bazel/blob/772e08e10c5c36ffbb2f79fe3f106a81559607b6/src/main/cpp/blaze.cc#L678-L722) reads the server's saved command line and kills it if the startup options differ, printing which options are only in the old and only in the new. The server holds caches only, so killing it loses time, never work.

**Gradle: ignore instead of replace.** "A given Gradle version can only connect to Daemons of the same version" ([gradle_daemon.adoc L94](https://github.com/gradle/gradle/blob/63acc5b0a6b695bb3086d422b57d51f43b0b4305/platforms/documentation/docs/src/docs/userguide/reference/runtime-configuration/gradle_daemon.adoc#L94)). The registry is per version. Compatibility is "exact matches" of Java version, JVM attributes and properties, and Gradle version ([L539-560](https://github.com/gradle/gradle/blob/63acc5b0a6b695bb3086d422b57d51f43b0b4305/platforms/documentation/docs/src/docs/userguide/reference/runtime-configuration/gradle_daemon.adoc#L539-L560)), and the client explains a refusal with `whyUnsatisfied` ([DaemonCompatibilitySpec L42-55](https://github.com/gradle/gradle/blob/63acc5b0a6b695bb3086d422b57d51f43b0b4305/platforms/core-runtime/daemon-protocol/src/main/java/org/gradle/launcher/daemon/context/DaemonCompatibilitySpec.java#L42-L55)). Old daemons idle out after 3 hours.

**Docker: negotiate down.** The client pings, reads the daemon's API version and, "if server version is lower than the client version, downgrade" ([client.go L331-363](https://github.com/docker/cli/blob/5e7b585d539ef4051491c48628f5f02a659209b5/vendor/github.com/moby/moby/client/client.go#L331-L363)). Below the client's minimum it errors. The daemon keeps serving old API versions under versioned paths.

**tailscale: report and warn.** Every LocalAPI reply carries `Tailscale-Version` ([localapi.go L256](https://github.com/tailscale/tailscale/blob/e5d2d6db71338a1c600b68658c281e4ee1f39adc/ipn/localapi/localapi.go#L256)). The client compares it with its own ([local.go L184-200](https://github.com/tailscale/tailscale/blob/e5d2d6db71338a1c600b68658c281e4ee1f39adc/client/local/local.go#L184-L200)), and the CLI prints "Warning: client version %q != tailscaled server version %q" once ([cli.go L117-121](https://github.com/tailscale/tailscale/blob/e5d2d6db71338a1c600b68658c281e4ee1f39adc/cmd/tailscale/cli/cli.go#L117-L121)). The JSON API is kept compatible by hand. Retired notify options keep their bit reserved ([backend.go L92-116](https://github.com/tailscale/tailscale/blob/e5d2d6db71338a1c600b68658c281e4ee1f39adc/ipn/backend.go#L92-L116)).

**gpg-agent: warn about older servers.** "server '%s' is older than us (%s < %s)", then "Use the command \"gpgconf --kill all\" to restart them" ([asshelp.c L756-790](https://github.com/gpg/gnupg/blob/6e43bd7e53f600b0ec5f1398aa304668cf3bb26d/common/asshelp.c#L756-L790)).

**atuin: builds must match, the client replaces older daemons.** The design is written out in [versioning.rs L1-44](https://github.com/atuinsh/atuin/blob/b70da94afc964258bd20ae7d7d8ba9de7a9ab489/crates/atuin-daemon/src/grpc/versioning.rs#L1-L44):

- "Every client request carries the client's build in the [`BUILD_HEADER_KEY`] header and every response carries the daemon's. The daemon refuses a request from another build before decoding it."
- "Only `Status` and `Shutdown` pass between builds: they are how a client finds a daemon of another build and replaces it." Those two must stay compatible forever. Everything else may change freely: "There is no protocol version to bump."
- On `brew upgrade`, which relinks the binary but doesn't restart the service, "the first client of the new build has launchd restart it (`launchctl kickstart -k`)".

The shell hook treats a build mismatch like a connection failure and falls back ([daemon.rs L107-115](https://github.com/atuinsh/atuin/blob/b70da94afc964258bd20ae7d7d8ba9de7a9ab489/crates/atuin/src/command/client/daemon.rs#L107-L115)).

**sccache: no check.** A mismatched client gets "Failed to send data to or receive data from server. Mismatch of client/server versions?" ([commands.rs L373](https://github.com/mozilla/sccache/blob/29f0f592d14141de0a11afea48c61ede4fd2f33f/src/commands.rs#L373)).

**How in-flight work survives.** None of the build tools try: Bazel and Gradle hold caches, and killing them loses time only. tmux never restarts its server because the server is the work. tailscaled keeps durable state (prefs, keys) in a state file and rebuilds everything else on start. atuin's daemon keeps commands that are in flight in memory, and the shell hook's local fallback (below) covers the gap. For wisp the journal note already gives the answer: flows are stored as runs with steps, owned by a process, and any later process can claim a run whose owner is dead. A daemon restart is one more owner dying.

## 3. Transport and API

| Tool | Transport | Framing | Auth |
|---|---|---|---|
| tmux | Unix socket in a 0700 folder | `imsg` with a version in the header; can pass file descriptors | `getpeereid` plus an access list |
| watchman | Unix socket | JSON or BSER, length-prefixed PDUs ([bser.md](https://github.com/facebook/watchman/blob/2042e792066157f539e4481712b1119e87dd29af/website/docs/bser.md)) | socket folder permissions |
| gpg-agent | Unix socket | Assuan (line based) | socket folder permissions |
| ssh-agent | Unix socket | SSH agent protocol | peer euid check |
| Bazel | gRPC on localhost TCP; address in the output base | protobuf; `Run` streams the output ([command_server.proto L282-292](https://github.com/bazelbuild/bazel/blob/772e08e10c5c36ffbb2f79fe3f106a81559607b6/src/main/protobuf/command_server.proto#L282-L292)) | request and response cookies, "a rudimentary form of mutual authentication" ([L32-35](https://github.com/bazelbuild/bazel/blob/772e08e10c5c36ffbb2f79fe3f106a81559607b6/src/main/protobuf/command_server.proto#L32-L35), [L243-256](https://github.com/bazelbuild/bazel/blob/772e08e10c5c36ffbb2f79fe3f106a81559607b6/src/main/protobuf/command_server.proto#L243-L256)) |
| Gradle | TCP; address in the registry | its own serialization | per-daemon token |
| sccache | TCP port 4226, or a Unix socket with `SCCACHE_SERVER_UDS` | length-prefixed bincode | none on TCP |
| Docker | Unix socket `/var/run/docker.sock` | HTTP and JSON, versioned paths | socket file group |
| tailscaled | Unix socket, mode 0666 where peer credentials work, else 0600 ([unixsocket.go L82-91](https://github.com/tailscale/tailscale/blob/e5d2d6db71338a1c600b68658c281e4ee1f39adc/safesocket/unixsocket.go#L82-L91)) | HTTP and JSON under `/localapi/v0/`; the client dials `local-tailscaled.sock:80` through a custom dialer | peer credentials per connection |
| atuin | Unix socket (or TCP) | gRPC (tonic) | socket folder; build header |

**Socket location on macOS.** `$TMPDIR` on macOS is a per-user folder under `/var/folders`, already private to the user. tmux uses `/tmp/tmux-<uid>`, atuin `$TMPDIR/atuin-$UID/`, gnupg `~/.gnupg`, ssh-agent `~/.ssh/agent`, watchman a state folder. There's no `XDG_RUNTIME_DIR` on macOS, and `~/Library/Application Support` contains a space, which every hand-written `nc -U` or `curl --unix-socket` line then has to quote. Unix socket paths on macOS are limited to 104 bytes; tmux checks for `ENAMETOOLONG` itself ([client.c L112-118](https://github.com/tmux/tmux/blob/266b9517f2f611b11e7e8c9dbbbd9913ae3586fd/client.c#L112-L118)). watchman left `TMPDIR` because some environments change it, which would split clients between two daemons.

**Which fits a Go CLI.** HTTP/1.1 with JSON over a Unix socket, as tailscale does:

- Standard library only: `net/http` serves on any `net.Listener`, and the client is an `http.Client` whose `Transport.DialContext` dials the socket. No code generation, no new modules. wisp has neither protobuf nor gRPC today.
- Streaming works: a handler writes newline-delimited JSON and calls `Flush`, the client reads it with a `json.Decoder`. tailscale's `WatchIPNBus` is exactly this ([localapi.go L889-930](https://github.com/tailscale/tailscale/blob/e5d2d6db71338a1c600b68658c281e4ee1f39adc/ipn/localapi/localapi.go#L889-L930)).
- Headers carry versions and the actor without touching bodies. Status codes carry errors.
- Debuggable with `curl --unix-socket ~/.local/state/wisp/wispd.sock http://wispd/v1/hello`.
- The same handler can be called in-process through an `http.RoundTripper` that calls `ServeHTTP` directly, which makes inline mode and tests cheap. tailscale's client takes a custom `Transport` for the same reason ([local.go L160-170](https://github.com/tailscale/tailscale/blob/e5d2d6db71338a1c600b68658c281e4ee1f39adc/client/local/local.go#L160-L170)).
- Cost is fine: 76 µs per new connection and request here.

gRPC would bring typed schemas and good streaming, at the cost of protobuf, generated code and a larger binary. That pays off for Bazel's Java server and multi-language clients, not for one Go binary talking to itself. JSON-RPC has no maintained server in the Go standard library (`net/rpc/jsonrpc` is frozen and speaks JSON-RPC 1.0). A custom framing like tmux's is only worth it for passing file descriptors, which wisp doesn't need.

## 4. Pushing changes to clients

### tailscale's IPN bus

A watcher asks for what it wants with a bit mask ([backend.go L73-228](https://github.com/tailscale/tailscale/blob/e5d2d6db71338a1c600b68658c281e4ee1f39adc/ipn/backend.go#L73-L228)). `NotifyInitialState`, `NotifyInitialPrefs` and `NotifyInitialStatus` put the current state in the first message, "sent immediately". Later messages are deltas, with `NotifyPeerChanges` (whole peers) or `NotifyPeerPatches` (narrow fields) for the large part of the state. The comment on `NotifyInitialStatus` explains the purpose: it "lets a watcher stitch together a continuous view of the local node's state".

The server side, in [`WatchNotificationsAs`](https://github.com/tailscale/tailscale/blob/e5d2d6db71338a1c600b68658c281e4ee1f39adc/ipn/ipnlocal/local.go#L4023-L4116):

- Each watcher gets a channel of 128 messages and a session ID.
- "Build the initial notification under the same lock as the registration so nothing can slip onto the channel ahead of it." Every change is published while holding the same lock, so the first message and the deltas line up with no gap and no overlap.
- When a watcher's channel is full ([L4473-4494](https://github.com/tailscale/tailscale/blob/e5d2d6db71338a1c600b68658c281e4ee1f39adc/ipn/ipnlocal/local.go#L4473-L4494)), the default is to close the watch with one final message, "IPN bus consumer fell behind; closing watch" ([L4513-4524](https://github.com/tailscale/tailscale/blob/e5d2d6db71338a1c600b68658c281e4ee1f39adc/ipn/ipnlocal/local.go#L4513-L4524)). With `NotifySuspendWhenBehind` the server instead sends one message with `Suspended` set and nothing else until the client calls `resume-ipn-bus`. "Resuming replays the initial Notify and new notifications follow from there." In-process watchers may ask to block the producer instead, with a warning not to call back into the backend.

There are no sequence numbers. A watcher that is cut off reconnects and starts from a new initial message. The Go client wraps the stream as `WatchIPNBus(ctx, mask)` returning a watcher with `Next()` ([local.go L1516](https://github.com/tailscale/tailscale/blob/e5d2d6db71338a1c600b68658c281e4ee1f39adc/client/local/local.go#L1516), [L1674](https://github.com/tailscale/tailscale/blob/e5d2d6db71338a1c600b68658c281e4ee1f39adc/client/local/local.go#L1674)).

### Docker events

The daemon keeps the last 256 events. [`Subscribe`](https://github.com/moby/moby/blob/715acecd6f7e80c326035557d7047f2e27cb5db4/daemon/events/events.go#L33-L67) returns them plus a live channel, and holds the lock while doing both "so that an event cannot fall between the buffered snapshot and the live stream". The publisher waits at most 100 ms for a slow subscriber ([L25-30](https://github.com/moby/moby/blob/715acecd6f7e80c326035557d7047f2e27cb5db4/daemon/events/events.go#L25-L30)), and after that the event is lost for that subscriber, silently. Clients reconnect themselves: "It's up to the caller to reopen the stream in the event of an error" ([system_events.go L28-31](https://github.com/docker/cli/blob/5e7b585d539ef4051491c48628f5f02a659209b5/vendor/github.com/moby/moby/client/system_events.go#L28-L31)). Events are history, not state: a client that wants the containers' state lists them, then follows events, and has to handle the overlap itself.

### watchman subscriptions and clocks

On subscribe, "the expression term is evaluated and if any files match, a subscription notification packet is generated and sent" right away, then again after each change settles ([subscribe.md L42-76](https://github.com/facebook/watchman/blob/2042e792066157f539e4481712b1119e87dd29af/website/docs/cmd/subscribe.md#L42-L76)). Each packet carries a `clock`. "The suggested mode of operation is for the client process to maintain its own local copy of the last 'clock' value and use that to establish the subscription when it first connects", passing it as `since`.

The clock string is `c:<start time>:<pid>:<root>:<ticks>` ([Clock.cpp L212-225](https://github.com/facebook/watchman/blob/2042e792066157f539e4481712b1119e87dd29af/watchman/Clock.cpp#L212-L225)). Because it names the process, a clock from a daemon that has since restarted can't be confused with one from the current daemon. Such a query is a *fresh instance*: it returns every file that exists, marked new, or nothing with `is_fresh_instance` set ([file-query.md L70-81](https://github.com/facebook/watchman/blob/2042e792066157f539e4481712b1119e87dd29af/website/docs/file-query.md#L70-L81)). The clock docs warn against timestamps: "Using a timestamp is prone to race conditions" ([clockspec.md](https://github.com/facebook/watchman/blob/2042e792066157f539e4481712b1119e87dd29af/website/docs/clockspec.md)).

This is epoch plus sequence number: same epoch, send changes after the sequence number; different epoch, start over from a snapshot.

### tmux control mode

`tmux -C` turns a client into a line protocol. Command output comes between `%begin` and `%end`, and notifications such as `%sessions-changed` arrive between them ([control-notify.c L270-292](https://github.com/tmux/tmux/blob/266b9517f2f611b11e7e8c9dbbbd9913ae3586fd/control-notify.c#L270-L292)). Most notifications say only that something changed, and the client asks again: they are invalidations, not deltas. `refresh-client -B` subscribes to a format, and tmux reports changes "with the `%subscription-changed` notification, at most once a second" ([tmux.1 L1551-1563](https://github.com/tmux/tmux/blob/266b9517f2f611b11e7e8c9dbbbd9913ae3586fd/tmux.1#L1551-L1563)). A control client whose buffered output grows too large is disconnected with "too far behind" ([control.c L430-450](https://github.com/tmux/tmux/blob/266b9517f2f611b11e7e8c9dbbbd9913ae3586fd/control.c#L430-L450)).

### What carries over

1. Send state first, then changes, and take the state and register the subscriber under one lock (tailscale, Docker).
2. Tag messages with the daemon's epoch, so a reconnect after a restart knows to start over (watchman).
3. Bound each subscriber's queue. When it overflows, tell the subscriber and make it start over. Never drop silently (Docker does, and it's the weak spot).
4. A full snapshot per reconnect is fine when the state is small. wisp's picker state is tens of tasks.

## 5. When the daemon is down or slow

| Tool | Daemon down | Daemon slow or hung | Budget |
|---|---|---|---|
| Docker CLI | fail: "Cannot connect to the Docker daemon at %s. Is the docker daemon running?" ([errors.go L28-40](https://github.com/docker/cli/blob/5e7b585d539ef4051491c48628f5f02a659209b5/vendor/github.com/moby/moby/client/errors.go#L28-L40)) | waits | none |
| tailscale CLI | retries only in its first 2-5 s, then explains what it found: no process, or a process that doesn't answer ([diag.go L50-72](https://github.com/tailscale/tailscale/blob/e5d2d6db71338a1c600b68658c281e4ee1f39adc/cmd/tailscale/cli/diag.go#L50-L72)) | waits | 2-5 s |
| tmux | starts the server | waits | none |
| Bazel | starts the server, waits | kills a server with a PID file that doesn't answer, starts another | `--local_startup_timeout_secs`; messages every 10 s |
| gpg tools | start the agent | wait | 8 s |
| watchman | starts it; with `--no-spawn` runs `find` in-process ("client mode") ([cli-options.md L78-92](https://github.com/facebook/watchman/blob/2042e792066157f539e4481712b1119e87dd29af/website/docs/cli-options.md#L78-L92)) | waits | about 10 s of retries |
| sccache | starts it; with `SCCACHE_IGNORE_SERVER_IO_ERROR=1` compiles locally: "failed to connect to or start server, compiling locally instead" ([commands.rs L1048-1068](https://github.com/mozilla/sccache/blob/29f0f592d14141de0a11afea48c61ede4fd2f33f/src/commands.rs#L1048-L1068)) | — | 10 s startup |
| nix | the `auto` store uses the local store if the state folder is writable, else the daemon if its socket exists ([store-registration.cc L38-98](https://github.com/NixOS/nix/blob/8d53aae8b331c37b217fa7ca683c1afed530080d/src/libstore/store-registration.cc#L38-L98)) | waits | none |
| atuin shell hook | autostart if enabled, else writes the history entry straight to the local SQLite database; `history end` finishes it there too ([history.rs L585-620](https://github.com/atuinsh/atuin/blob/b70da94afc964258bd20ae7d7d8ba9de7a9ab489/crates/atuin/src/command/client/history.rs#L585-L620)) | same fallback | 2 s plus 2 s boot |
| starship | no daemon; each external command gets `command_timeout` 500 ms, directory scans `scan_timeout` 30 ms ([starship_root.rs L163-164](https://github.com/starship/starship/blob/c00f8dc51a7b185c770e8cefa5296b3ba588e38b/src/configs/starship_root.rs#L163-L164)) | — | 500 ms |
| direnv | no daemon; warns when `.envrc` runs longer than `warn_timeout`, 5 s ([config.go L124](https://github.com/direnv/direnv/blob/3d0b4ae1ed83064a10ada052949596e7463a8768/internal/cmd/config.go#L124)) | — | 5 s, warning only |
| zoxide | no daemon; the shell hook runs `zoxide add` synchronously on each directory change ([zsh.txt L38](https://github.com/ajeetdsouza/zoxide/blob/155acd3c836306a662b02983e4b77bcfe3a5e9dd/templates/zsh.txt#L38)), which rewrites the database through a temp file and rename ([util.rs L159-180](https://github.com/ajeetdsouza/zoxide/blob/155acd3c836306a662b02983e4b77bcfe3a5e9dd/src/util.rs#L159-L180)) | — | the write itself |

atuin is the one to study for hooks. Its fallback works because both paths write the same SQLite database, and the daemon's own store tolerates rows it didn't write. It also shows the cost: with the daemon down, every shell command pays for opening SQLite and loading an encryption key, which is what the daemon was meant to avoid.

**What Claude Code does with a hook** ([hooks reference](https://code.claude.com/docs/en/hooks)): a command hook's timeout defaults to 600 s. Matching hooks run in parallel. Any exit code other than 2, and any timeout, is "a non-blocking error … The action proceeds", unless the hook sets `onFailure: "block"`. Exit 2 blocks on events that can block. A hook marked `async: true` "runs in the background without blocking". So a slow wisp hook never fails an agent, but it does stall it for as long as it runs, on every prompt and tool call.

**wisp today.** `wisp hook claude <event>` opens SQLite with `busy_timeout(5000)` (`store/store.go:107`), calls tmux three or four times, runs `ps`, and spawns `_notify` (`command/status.go:205-289`). While another process holds the write lock, a hook can wait up to 5 s. The `_hook PreToolUse|PostToolUse` router answers before it records anything (`command/hook_router.go:80-82`) and lets the call through on its own failures. That's the right shape.

## Comparison

| | tmux | Bazel | Gradle | watchman | gpg-agent | sccache | nix-daemon | Docker | tailscaled | atuin |
|---|---|---|---|---|---|---|---|---|---|---|
| Started by | client (fork) | client | client | client; launchd agent on macOS | client (spawn) | client (re-exec) | launchd daemon | launchd / systemd | launchd daemon | client, or launchd agent |
| How a client finds it | socket in `/tmp/tmux-<uid>` | output base files | registry file per version | state folder | socket folder | fixed port or socket | fixed socket | fixed socket | fixed socket | pidfile plus socket path list |
| Single instance | socket plus start lock | output base lock; PID file | registry | flock on pidfile | dotlock while spawning | lock file beside socket | service manager | service manager | dial before listen | flock on pidfile; startup lock |
| Stale or crashed | `ECONNREFUSED` then unlink under lock | kill by PID file | registry entry dropped | lock free, so start | connect fails, so start | `ECONNREFUSED` | launchd restarts | — | launchd | pidfile unlocked; evict unresponsive |
| Self-check | recreates socket on `SIGUSR1` | — | memory, idle | pings its own socket | exits when socket removed | — | — | — | — | — |
| Version skew | hard fail | kill and restart | ignore, start another | — | warn | none | — | negotiate down | warn | builds must match; replace older, keep newer |
| Transport | custom, Unix socket | gRPC, TCP | custom, TCP | JSON/BSER, Unix socket | Assuan | bincode | Nix protocol | HTTP/JSON | HTTP/JSON, Unix socket | gRPC, Unix socket |
| Push | control mode; invalidations; subscriptions at most 1/s | streamed command output | streamed output | subscriptions with clocks | — | — | — | events: last 256 plus live | IPN bus: initial state plus deltas | `subscribe` stream |
| Slow subscriber | "too far behind", disconnect | — | — | — | — | — | — | dropped after 100 ms | closed (or suspended) at 128 | — |
| Daemon down | start it | start it | start it | start it; client mode | start it, wait 8 s | start it; optional local compile | local store if writable | fail fast | fail with diagnosis | local database |
| Idle exit | no sessions | 3 h | 3 h, low memory | — | — | 10 min | never | never | never | never |
| Logs | `-v` files | `jvm.out`, printed on startup crash | `daemon-<pid>.out.log` | `--logfile` | `log-file` | `SCCACHE_ERROR_LOG` | launchd `StandardErrorPath` | daemon log | logtail | log file |

## Pitfalls reported by these projects

1. **A daemon started from a hook keeps the hook's pipes open.** Claude Code reads a hook's stdout until end of file. If the daemon inherits that pipe, the hook looks hung until the timeout. Every spawner here closes or redirects the child's stdio: watchman calls `close_random_fds()` before spawning, gpg spawns with `STDIO_NUL`, sccache redirects stderr to its log. In Go, a nil `cmd.Stdout` already means `/dev/null`. The rule is never to pass `os.Stdout` or `os.Stderr` to the daemon.
2. **Process group and session.** Without `setsid` the daemon dies with the terminal, tmux pane or Claude Code process that started it. watchman's double fork exists for this: "won't get killed off when your shell exits".
3. **Two clients start two daemons.** tmux takes a start lock and then connects again ("Always retry at least once"). atuin holds a startup lock across find and spawn. watchman treats `FailedToLock` as "someone else is starting it" and keeps retrying the command. The daemon's own instance lock is the final check, and a second daemon that can't take it must exit quietly.
4. **Stale socket files and PID files.** A socket file outlives its process. Only the process holding the instance lock may unlink it (tmux). Bazel's PID file comment lists the races, and says it "could do with a bit more care, since PIDs can be reused". Colima's `kill -0` has the same flaw. Use the flock to decide liveness, and store PID with start time only for messages and for killing a hung daemon.
5. **The socket file disappears.** Cleaners and other instances remove it. gpg-agent exits when its socket is removed, watchman pings itself to detect it, tmux recreates it on `SIGUSR1`. Not checked in this note: whether macOS's periodic cleanup of `/tmp` and `/var/folders` would touch a socket. A folder under `~/.local/state` avoids the question.
6. **Version skew with long-lived clients.** The picker runs for days. When the binary changes, an old picker talks to a new daemon, or the reverse. tmux fails hard, atuin refuses, tailscale warns. Whatever the rule, it must be decided per request, not only at connect time, because the daemon may be replaced under an open connection.
7. **Lost updates between snapshot and subscription.** tailscale and Docker both state it in comments and fix it with one lock. A picker that loads state and then subscribes, in two calls, will miss changes in between.
8. **Slow subscribers.** Docker drops events after 100 ms. tailscale closes at 128 queued, tmux at a byte limit. A picker frozen in a background tmux window must not make the daemon block or grow memory. It must be cut off with a "start over" message.
9. **launchd's environment and domain.** A launchd job doesn't get the user's shell `PATH`, which is why watchman copies `PATH` into its plist. atuin only uses the `gui/<uid>` domain, which exists only for the user at the console, and stopped letting launchd own the socket because launchd created the socket's folder as root. watchman's tmux hint is the same domain problem seen from a tmux session.
10. **The first client decides the daemon's environment.** An autostarted daemon inherits the environment of whichever client started it: a hook under Claude Code, a cron job, the picker. tmux has the same issue with `update-environment`. wisp's daemon runs git, tmux and user hooks, so its `PATH`, `WISP_TMUX_SOCKET` and the like must come from config or from each request, not from whoever started it.
11. **Startup failures are invisible.** A daemon that crashes while starting has no terminal. Bazel prints the server log to the user's terminal when the server dies during startup. sccache sends an explicit startup status with the reason. gpg prints "waiting for the agent to come up".
12. **`fsync` on macOS is slow.** Measured here: 4 ms p50, 9 ms p99 for one small append. That doubles a hook's cost. Spool writes should rely on `rename` being atomic, and accept that a kernel panic or power loss may lose the last few status events.
13. **A timeout is ambiguous.** A hook that gives up after 30 ms doesn't know if the daemon applied the event. Spooling it too delivers it twice. Each event needs an idempotency key, as the journal note concluded for steps.
14. **Spooled events arrive late and out of order.** A `Stop` spooled during a restart could overwrite a later `UserPromptSubmit` that reached the new daemon directly. Events must carry the time the hook saw them, and status changes must not go backwards in time.
15. **`http.Server.Shutdown` waits for streams forever.** Watch handlers never go idle. They must end when the server's context ends (tailscale's `BaseContext`).

## Design for wisp

### What the daemon owns, and what stays in clients

`wispd` owns everything that writes the database or needs a timer:

- the SQLite database (the only writer);
- running flows from the journal, resuming orphaned runs, and pruning;
- status changes from hooks, the 2-second delayed notification (today's `_notify`), and the status checks `wisp status-line` runs today (`check`, `command/status.go:379`);
- cleanup and purge (`_cleanup`, `_purge`), snapshots for restore, and backups.

These stay in client processes, because they need the user's terminal or must not depend on the daemon:

- attaching or switching the terminal (`tmux attach`, `switch-client`) after a flow finishes;
- the `_hook PreToolUse|PostToolUse` router's decision. It reads settings and runs repo hooks, needs no database writes, and must answer even with the daemon down. It sends its `hook_blocked` and `router_error` events like any other hook event (below);
- reading stdin, and printing hook JSON to stdout.

### Starting it: on demand by default, launchd optional

**One binary.** `wispd` is `wisp _daemon`, the same executable, started through `os.Executable()`. The daemon and every client are then always replaced together on disk, and "build mismatch" can only mean "a process started before the upgrade".

**Autostart.** Any client may start it, in one of two modes:

| Client | Mode | Waits |
|---|---|---|
| `wisp` commands, the picker | `Ensure`: start if needed and wait until it answers; replace it if it's an older build | up to 2 s, printing "starting wispd…" after 300 ms; on failure prints the last 20 lines of `wispd.log`, as Bazel does |
| `wisp hook claude`, `wisp _hook`, `wisp status-line`, tmux hooks | `Kick`: start it if no one else is starting it, and return at once | no |

Starting works like sccache: take `start.lock` with `LOCK_NB` (if it's held, someone else is starting it, so `Kick` returns and `Ensure` waits), dial again (tmux's "retry at least once"), then run `exec.Command(exe, "_daemon")` with `Setsid`, stdin, stdout and stderr on `/dev/null`, and a readiness pipe as fd 3. The daemon writes `ready <build>` on fd 3 once it listens. `Kick` closes its end of the pipe without reading.

`wisp status-line` runs every 5 seconds from tmux's status bar. Because it kicks the daemon, a crashed daemon comes back within about 5 seconds while any tmux client is attached, with no launchd needed.

**launchd (optional).** `wisp daemon install` writes `~/Library/LaunchAgents/dev.wisp.daemon.plist` and loads it with `launchctl bootstrap gui/<uid>`:

- `ProgramArguments`: the absolute path of `wisp`, `_daemon`, `--launchd`;
- `RunAtLoad` true, `KeepAlive` = `{SuccessfulExit: false}`, so launchd restarts it after a crash or a restart exit, and not after a clean idle exit;
- `EnvironmentVariables`: `PATH` and wisp's tmux socket setting, copied from the shell that ran `install` (watchman does the same);
- `StandardErrorPath`: `~/.local/state/wisp/logs/wispd.log`.

The socket stays the daemon's own, not launchd's (atuin's reason: launchd would create the folder as root). When the agent is installed, `Ensure` and `Kick` run `launchctl kickstart gui/<uid>/dev.wisp.daemon` instead of spawning, so launchd stays the only parent. `wisp daemon uninstall` removes it. If the plist's path no longer points at the running binary (moved install), `wisp doctor` says so.

**Idle exit.** Only in on-demand mode: exit after 1 hour with no live wisp tmux sessions, no unfinished flow runs, no open watchers and nothing in the spool. tmux's `exit-empty` is the model. Under launchd it never exits idle.

### Single instance and stale detection

Files, all in `~/.local/state/wisp/` (the folder wisp already uses, mode 0700):

| File | Who writes it | Purpose |
|---|---|---|
| `wispd.lock` | the daemon, `flock(LOCK_EX\|LOCK_NB)`, held for its whole life | instance lock. Free means no daemon, whatever else is on disk |
| `wispd.sock` | the daemon, only while holding the lock | the socket, mode 0600 |
| `wispd.json` | the daemon, written to a temp file then renamed, after it listens | `{pid, started, build, api, epoch, exe, socket}` for messages, `wisp daemon status`, and killing a hung daemon |
| `start.lock` | a client, while starting the daemon | keeps two clients from spawning at once |
| `spool/` | hooks | events waiting for the daemon |
| `logs/wispd.log` | the daemon | its log; its stderr goes here too, so panics land in it |

The socket path is about 48 bytes for a normal home folder. If `XDG_STATE_HOME` makes it longer than 100 bytes, use `$TMPDIR/wisp-<uid>/wispd.sock` and record the choice in `wispd.json`.

**How a client decides what it found** (`Probe`):

| Dial result | `wispd.lock` | State | Action |
|---|---|---|---|
| connects, `/v1/hello` answers in time | held | Up | use it (subject to the version rules) |
| `ENOENT` or `ECONNREFUSED` | free | Down | start it |
| `ENOENT` or `ECONNREFUSED` | held | Booting | wait (atuin's `find_booting`) |
| connects, no answer within 1 s | held | Hung | `Ensure` only: `SIGTERM` the PID in `wispd.json` if its start time matches, `SIGKILL` after 3 s, then start (Bazel's "Killed non-responsive server process"). Hooks never kill |
| connects, no answer | free | impossible | remove the socket file under `start.lock`, then start |

Checking the lock from a client is a `flock(LOCK_SH|LOCK_NB)` attempt that is released at once. It costs microseconds and only `Ensure` and `Probe` do it, never the hook's fast path.

**Daemon start order.**

1. Open the log. Take `wispd.lock`. If it's held, exit 0: another daemon won.
2. Remove any socket file (safe: only the lock holder gets here), listen, `chmod 0600`.
3. Write `wispd.json`. Write `ready` on fd 3 if present.
4. Serve `/v1/hello` at once. Every other endpoint waits for step 5, except the hook endpoint, which writes to the spool while the daemon isn't ready (tailscale's `awaitBackend`, without making hooks wait).
5. Open the store and run migrations. Ingest the spool. Claim orphaned flow runs (below). Start the timers: notifications, status checks every 5 s, purge, backups, the self-checks.
6. Every 60 seconds, `stat` the socket path and compare its inode with the one it created. If it's gone or different, log it and drain (gpg-agent and watchman both exit in this case).

**Peer check.** In `ConnContext`, read `LOCAL_PEERCRED` and reject any user ID other than the daemon's. Read `LOCAL_PEERPID` for the log and for the actor of events. The 0700 folder already keeps other users out. The check costs one `getsockopt` and catches a misconfigured folder.

### Transport and API

HTTP/1.1 and JSON over `wispd.sock`, all paths under `/v1/`. The host name in URLs is `wispd` and is ignored. Streams are newline-delimited JSON.

| Method and path | Used by | What it does |
|---|---|---|
| `GET /v1/hello` | every client | build, API range, PID, start time, epoch, executable, draining |
| `POST /v1/hooks/claude` | `wisp hook claude` | ingest one hook event (idempotent by ID); returns any stdout the hook must print (the title on `UserPromptSubmit`) |
| `POST /v1/events` | `_hook` router, `pane` commands, tmux hooks | ingest one event (idempotent by ID) |
| `POST /v1/flows/{flow}` | CLI | start a run; replies with the run ID, then streams progress if asked |
| `GET /v1/runs/{id}/watch` | CLI | follow a run: its current state, then step changes, then the end |
| `POST /v1/runs/{id}/continue`, `/abort`, `/skip` | CLI | the journal's `--continue`, `--abort`, `--skip` |
| `GET /v1/watch?topics=tasks,status,runs` | picker | snapshot, then deltas |
| `GET /v1/status-line` | `wisp status-line` | the queue line, from memory |
| `GET /v1/tasks`, `/v1/tasks/{name}`, … | CLI reads | what `list` and `info` read today |
| `POST /v1/drain?reason=` | `Ensure` replacing an old daemon; `wisp daemon restart` | stop taking flows, finish to a step boundary, exit 75 |

Every request sends `Wisp-Build`, `Wisp-API` and `Wisp-Client` (cli, hook, picker). Every reply sends the daemon's `Wisp-Build`, `Wisp-API` and `Wisp-Epoch`. The client sends its context in the body where the daemon needs it: working folder, `$TMUX_PANE`, the tmux client, and the environment variables a flow passes on to user hooks and setup scripts. The daemon can't see a client's environment, and must not use its own for those.

### The picker's subscription

`GET /v1/watch` returns a stream of `wire.Message`:

```
{"epoch":"01JF…","seq":412,"kind":"snapshot","snapshot":{"tasks":[…],"runs":[…],"queue":[…]}}
{"epoch":"01JF…","seq":413,"kind":"changes","changes":[{"op":"upsert","task":{…}}]}
{"epoch":"01JF…","seq":414,"kind":"changes","changes":[{"op":"remove","task_id":"…"}]}
{"epoch":"01JF…","kind":"resync","reason":"fell behind"}
{"epoch":"01JF…","kind":"restarting","reason":"new build"}
```

- **One lock.** The bus assigns sequence numbers and fans out deltas under a mutex. `Subscribe` takes the snapshot and registers the subscriber under that same mutex, as tailscale and Docker do. The snapshot's `seq` is the last change it includes.
- **Deltas are whole rows.** A change replaces a task's whole picker row, or removes it, like tailscale's full-node `PeersChanged`. Rows are small, and the picker never has to merge field patches.
- **Where deltas come from.** Domains keep writing `events` rows in their transactions, as the journal note already requires. The store calls an after-commit hook with the committed events. `wispd` maps events to changed task IDs, rebuilds those rows, and publishes. Status checks that find tmux or agent changes go through the same path. No domain package knows the bus exists.
- **Slow picker.** 64 messages queued per subscriber. On overflow, the bus drops the queue, sends `resync`, and closes the stream. The picker reconnects and gets a new snapshot.
- **Reconnect.** On any stream error the picker keeps showing what it has, shows "reconnecting", and retries with backoff from 100 ms to 2 s, calling `Ensure`. A new connection always starts with a snapshot, so the epoch only matters for checking: a delta with an unknown epoch means "start over". With state this small there is no resume from a sequence number. The fields are there so one can be added later without changing the format.
- The picker's 1-second reload goes away. Its own restart when its binary changes (`command/pick.go:69-75`) stays, and it also restarts when `/v1/hello` reports a different build after a `restarting` message.

### Versions and upgrades

**Build** is the release plus the VCS revision from `debug.ReadBuildInfo`. **API** is an integer, starting at 1. The daemon accepts requests whose `Wisp-API` lies between its `MinAPI` and `API`.

| Situation | Who notices | What happens |
|---|---|---|
| Same build | — | normal |
| Daemon is older than the binary on disk | the daemon itself: it `stat`s its executable every 10 s, like the picker does today | it drains and exits 75. `Kick` from the next hook or status line starts the new build. Under launchd, `KeepAlive` restarts it |
| A new-build client reaches the old daemon before that | `Ensure` (CLI, picker) | sends `POST /v1/drain?reason=upgrade`, waits for the daemon to exit (up to 30 s while a step finishes, printing why), then starts the new one |
| A new-build hook reaches the old daemon | the hook | sends anyway if the API range allows (the usual case); otherwise spools and kicks. Hooks never wait for a drain |
| Old-build client (a picker from before the upgrade) reaches the new daemon | the daemon, per request | served if the client's API is in range; otherwise `426 Upgrade Required`, and the picker restarts itself |
| Daemon is newer than the client's binary (a downgrade) | `Ensure` | refuses with a message naming both builds, as atuin does. No replacing a newer daemon |

The rules for the API: adding fields and endpoints keeps the API number. Removing or changing the meaning of anything bumps it, and the daemon keeps serving the old number for at least one release. `/v1/hello` and `/v1/drain` must never change (atuin's `Status` and `Shutdown` rule).

**Draining.** The daemon stops accepting `POST /v1/flows` (`503` with `Retry-After: 1`), sends `restarting` to every watcher, and lets each running flow finish its current step, then stops it there with its owner cleared. It exits at once if no step is running, or after 30 s regardless. A step cut off by that limit, or by `kill -9`, is left `started` in the journal, and its probe decides on resume.

**Flows across a restart.** The journal note gave each run an owner (PID and start time) and a fencing number. In the daemon:

- The daemon is the owner of every run it executes.
- On start, step 5 claims every run whose owner is dead, using the journal's compare-and-set claim. A claimed run whose stored plan this binary understands, and whose next step is Local, Effect, or Blind with `Rerun`, continues automatically, because the person who started it already asked for it. Anything else (a Blind step with `Ask`, an unknown plan version, a probe answering `Unknown`) stops with its hint, and the picker shows the badge.
- The CLI that started the run follows it with `GET /v1/runs/{id}/watch`. If the stream drops, the CLI calls `Ensure` and watches the same run ID on the new daemon, printing "wispd restarted; resuming". The user's command finishes as if nothing happened, or ends with the run's hint.

### The Claude Code hook path

`wisp hook claude <event>` becomes:

1. Read stdin (capped at 1 MiB) and `$TMUX_PANE`. With no pane, exit 0, as today.
2. Build a `wire.HookEnvelope`: ID (a ULID, which sorts by time), `At` (wall clock, nanoseconds), the event, pane, parent PID, working folder and the raw JSON.
3. Dial `wispd.sock` and `POST /v1/hooks/claude` with a **30 ms** deadline for the whole exchange. The daemon records the event in its inbox in one short transaction and replies, before applying it. Expected: well under 1 ms.
4. On success, print the reply's stdout, if any, and exit 0.
5. On any failure (no socket, refused, timeout, a non-2xx reply), write the envelope to the spool, call `Kick`, and exit 0. Print nothing: `UserPromptSubmit` goes without a title change this once.

Total cost, from the measurements above: about 4 ms with the daemon up, about 4 ms with it down (spool write and a spawn attempt), and at most about 35 ms when the daemon is alive but stuck. Today's worst case is 5 s.

The `_hook` router keeps deciding in-process and sends its events through steps 2 to 5 after it has answered Claude Code.

**The spool** is a Maildir: `spool/tmp/` and `spool/new/`. `Put` creates `tmp/<ULID>.json` with `O_EXCL`, writes, closes, and renames it into `new/`. No lock, no `fsync`, no shared file, so concurrent hooks can't interleave. A hook killed mid-write leaves a file in `tmp/`, which the daemon deletes when it's older than an hour. Measured cost: about 0.1 ms.

**Ingesting.**

- When: at start (step 5), whenever the hook endpoint itself spooled during start, and on a 2-second timer while `new/` isn't empty. The folder is read with one `ReadDir`, so an empty spool costs nothing.
- How: read the files in ULID order, in batches of 200. One transaction inserts each envelope into `hook_inbox` (primary key = envelope ID, so a duplicate is skipped) and applies it, then the files are unlinked. A crash after commit and before unlink re-reads them, and the primary key skips them. A file that doesn't parse moves to `spool/bad/` and is logged.
- **Order and age rules.** A status change applies only if its `At` is newer than the pane's current status time, so a late spooled `Stop` can't undo a newer `UserPromptSubmit`. Events older than 30 s still update state but don't notify: a burst of stale "done" notifications after a restart is noise. `hook_inbox` rows are pruned after a day.
- **Size.** If the daemon never comes back, the spool grows by one small file per hook call. `wisp doctor` reports a non-empty spool with no daemon. Above 50,000 files, hooks stop spooling and append one line to `hook.log` instead.

An alternative was to keep atuin's fallback: open SQLite directly when the daemon is down. It was rejected because it brings back the 5-second busy wait, puts a second writer next to the daemon, and runs migrations from a hook.

### Inline mode

`WISP_NO_DAEMON=1` (and `wisp --no-daemon`) runs the daemon's server in the client process and talks to it through an in-process `http.RoundTripper`. It takes `wispd.lock` first, so it fails with "wispd is running; unset WISP_NO_DAEMON" if a daemon is up, and no daemon can start while it runs. This is watchman's client mode and nix's local store, and it keeps one code path: the client always speaks the API. Use it for tests, for debugging the daemon, and for recovery when the daemon can't start. Hooks never use it; they spool.

### Where wispd sits in the layering

```
apps        cli (command/)   hooks (command/hook*.go)   picker (pick/)   wispd (app/wispd)
              │                 │                          │               │ composition root:
              └──── daemon/client, daemon/spool, daemon/ctl ┘               │ store, journal,
                          │                                                 │ orchestration,
                     daemon/wire  ◄─────────────── daemon/server, daemon/bus┘ server, bus, timers
domain-orchestration   flows (add, remove, migrate), status, notify, cleanup   ◄── only wispd imports this
domains                task, worktree, session, setup, …
domain-platform        store, event, flow (journal), config, log
```

- `wispd` is an app, like the CLI. It builds the store, the journal, the orchestration services and the HTTP server, and owns the goroutines and timers. It is tailscale's `cmd/tailscaled`.
- `daemon/wire` holds request, reply and message types and header names. It imports nothing from wisp, so every app can use it.
- `daemon/client`, `daemon/spool` and `daemon/ctl` (paths, locks, probe, spawn) are what client apps import. tailscale's `client/local`.
- `daemon/server` holds the HTTP handlers, the version and peer checks, and readiness. It defines a `Backend` interface, which `wispd` satisfies with orchestration. tailscale's `ipnserver` plus `localapi`.
- `daemon/bus` is snapshot-plus-delta fan-out, with no wisp domain types beyond `wire`.
- **Rule:** `command/`, `pick/` and the hook handlers don't import domain-orchestration or the domains' write paths. A `go list -deps` test, or go-arch-lint, enforces it, as tailscale's `depaware.txt` test does. The only bridge is inline mode, which calls `wispd.Inline`, and it lives in `main.go`.

### Packages and signatures

```go
// package wire: the daemon's wire format. No wisp imports.
package wire

const (
	API    = 1 // bump on an incompatible change
	MinAPI = 1 // oldest client API the daemon still serves

	HeaderBuild  = "Wisp-Build"
	HeaderAPI    = "Wisp-API"
	HeaderClient = "Wisp-Client" // cli | hook | picker | status-line
	HeaderEpoch  = "Wisp-Epoch"

	ExitRestart = 75 // the daemon wants to be started again (drain, new build)
)

type Hello struct {
	Build        string
	API, MinAPI  int
	PID          int
	Started      time.Time
	Epoch        string // new for each daemon process
	Exe          string
	Ready        bool   // store open and spool ingested
	Draining     bool
	LaunchdAgent bool
}

// HookEnvelope is one hook call, as sent to the daemon or left in the spool.
type HookEnvelope struct {
	ID      string    // ULID; the idempotency key
	At      time.Time // when the hook ran; orders late events
	Source  string    // claude
	Event   string    // UserPromptSubmit, Stop, …
	Pane    string    // $TMUX_PANE
	PPID    int
	Cwd     string
	Payload json.RawMessage
}

type HookReply struct {
	Stdout json.RawMessage `json:",omitempty"` // printed by the hook as is
}

// Caller is what the daemon can't see for itself.
type Caller struct {
	Cwd        string
	TmuxPane   string
	TmuxClient string
	Env        map[string]string // PATH, HOME, SSH_AUTH_SOCK, … for user hooks
	Actor      string            // user | agent
}

type StartFlow struct {
	Flow   string
	Input  json.RawMessage
	Caller Caller
}

type MessageKind string

const (
	KindSnapshot   MessageKind = "snapshot"
	KindChanges    MessageKind = "changes"
	KindResync     MessageKind = "resync"
	KindRestarting MessageKind = "restarting"
)

type Message struct {
	Epoch    string
	Seq      uint64 `json:",omitempty"`
	Kind     MessageKind
	Snapshot *Snapshot `json:",omitempty"`
	Changes  []Change  `json:",omitempty"`
	Reason   string    `json:",omitempty"`
}

type Topics uint8 // TopicTasks | TopicStatus | TopicRuns

type Snapshot struct {
	Tasks []TaskRow
	Runs  []RunInfo
	Queue []QueueEntry
}

type Change struct {
	Op     string // upsert | remove
	Task   *TaskRow `json:",omitempty"`
	TaskID string   `json:",omitempty"`
	Run    *RunInfo `json:",omitempty"`
}

// RunEvent is one line of a run's progress stream.
type RunEvent struct {
	Run   RunInfo
	Step  string `json:",omitempty"`
	State string `json:",omitempty"` // started | done | skipped | failed
	Note  string `json:",omitempty"`
	Final bool   `json:",omitempty"`
}
```

```go
// package ctl (daemon/ctl): where the daemon lives, whether it runs, and
// starting or stopping it. Used by clients and by wispd.
package ctl

type Paths struct {
	Dir, Socket, Lock, Info, StartLock, Spool, Log string
}

func DefaultPaths() Paths

type State int

const (
	Down State = iota
	Booting
	Up
	Hung
)

// Probe dials the socket and, when needed, checks the instance lock.
func Probe(ctx context.Context, p Paths) (State, *wire.Hello, error)

type EnsureOptions struct {
	Wait            time.Duration // 2s for the CLI and picker
	Build           string        // this binary's build
	ReplaceOutdated bool
	Progress        func(msg string) // "starting wispd…"
}

// Ensure returns a client for a daemon of a compatible build, starting it,
// or draining and replacing an older one, as needed.
func Ensure(ctx context.Context, p Paths, opt EnsureOptions) (*client.Client, error)

// Kick starts the daemon if it's down and nobody else is starting it, and
// returns at once. For hooks and the status line.
func Kick(p Paths)

// Stop asks the daemon to drain, waits for it to exit, and kills it if it
// doesn't answer and its recorded pid and start time still match.
func Stop(ctx context.Context, p Paths, reason string) error

// Instance is the daemon's hold on the lock; wispd takes it first thing.
type Instance struct{ /* lock file, paths */ }

var ErrRunning = errors.New("wispd is already running")

func Acquire(p Paths) (*Instance, error) // flock LOCK_EX|LOCK_NB; ErrRunning
func (i *Instance) Listen() (*net.UnixListener, error) // removes the stale socket, listens, chmod 0600
func (i *Instance) Publish(info wire.Hello) error       // writes wispd.json
func (i *Instance) Release() error

// Launchd agent management for `wisp daemon install` and `uninstall`.
func InstallAgent(exe string, env map[string]string, p Paths) error
func UninstallAgent() error
func AgentInstalled() bool
```

```go
// package client (daemon/client): the daemon's API, for Go callers.
package client

type Client struct{ /* *http.Client, build, kind */ }

type Option func(*Client)

func WithTransport(rt http.RoundTripper) Option // inline mode and tests
func WithKind(kind string) Option                // Wisp-Client header

func New(socket, build string, opts ...Option) *Client

func (c *Client) Hello(ctx context.Context) (wire.Hello, error)
func (c *Client) PostHook(ctx context.Context, e wire.HookEnvelope) (wire.HookReply, error)
func (c *Client) PostEvent(ctx context.Context, e wire.HookEnvelope) error
func (c *Client) StartFlow(ctx context.Context, req wire.StartFlow) (*RunStream, error)
func (c *Client) WatchRun(ctx context.Context, runID string) (*RunStream, error)
func (c *Client) Continue(ctx context.Context, runID string, caller wire.Caller) (*RunStream, error)
func (c *Client) Abort(ctx context.Context, runID string, caller wire.Caller) (*RunStream, error)
func (c *Client) Watch(ctx context.Context, topics wire.Topics) (*Watcher, error)
func (c *Client) StatusLine(ctx context.Context) (string, error)
func (c *Client) Drain(ctx context.Context, reason string) error

type RunStream struct{ /* decoder, body */ }

func (s *RunStream) Next() (wire.RunEvent, error)
func (s *RunStream) Close() error

type Watcher struct{ /* decoder, body */ }

func (w *Watcher) Next() (wire.Message, error)
func (w *Watcher) Close() error

// Errors a caller branches on.
var ErrDown = errors.New("wispd is not running")

type BuildError struct{ Client, Daemon string; ClientAPI, DaemonMin, DaemonMax int }
type DrainingError struct{ RetryAfter time.Duration }
```

```go
// package spool (daemon/spool): events left for the daemon, one file each.
package spool

type Spool struct{ /* dir */ }

func Open(dir string) (*Spool, error) // makes tmp/, new/, bad/

// Put writes e to tmp/ and renames it into new/. No fsync.
func (s *Spool) Put(e wire.HookEnvelope) error

// Drain reads new/ in ID order, calls apply with up to batch envelopes,
// and removes their files once apply returns nil. Files that don't parse
// go to bad/.
func (s *Spool) Drain(ctx context.Context, batch int, apply func(context.Context, []wire.HookEnvelope) error) (int, error)

func (s *Spool) Len() (int, error)
func (s *Spool) Sweep(olderThan time.Duration) error // stale tmp/ files
```

```go
// package bus (daemon/bus): snapshot plus deltas, one lock.
package bus

type Bus struct{ /* mu, epoch, seq, subscribers */ }

// New takes the function that builds a full snapshot; Subscribe calls it
// under the bus lock.
func New(epoch string, snapshot func(wire.Topics) wire.Snapshot) *Bus

// Publish assigns the next sequence number and queues the changes for each
// subscriber; a full queue gets resync and is closed.
func (b *Bus) Publish(changes ...wire.Change)

// Subscribe returns the snapshot message and the channel of later messages.
func (b *Bus) Subscribe(ctx context.Context, topics wire.Topics) (first wire.Message, next <-chan wire.Message)

// Restarting tells every subscriber the daemon is going away.
func (b *Bus) Restarting(reason string)
```

```go
// package server (daemon/server): the HTTP API over the socket.
package server

// Backend is what the API needs from wisp; wispd implements it with
// domain-orchestration.
type Backend interface {
	Ready() bool
	IngestHooks(ctx context.Context, es []wire.HookEnvelope) ([]wire.HookReply, error)
	StartFlow(ctx context.Context, req wire.StartFlow) (runID string, err error)
	WatchRun(ctx context.Context, runID string, send func(wire.RunEvent) error) error
	Continue(ctx context.Context, runID string, caller wire.Caller) error
	Abort(ctx context.Context, runID string, caller wire.Caller) error
	StatusLine(ctx context.Context) (string, error)
	Tasks(ctx context.Context) ([]wire.TaskRow, error)
}

type Config struct {
	Backend  Backend
	Bus      *bus.Bus
	Spool    *spool.Spool // where the hook endpoint writes before Ready
	Hello    func() wire.Hello
	Draining func() bool
	Logf     func(format string, args ...any)
}

type Server struct{ /* … */ }

func New(cfg Config) *Server
func (s *Server) Handler() http.Handler

// Serve runs until ctx ends; every request's context derives from ctx, so
// streams end on shutdown.
func (s *Server) Serve(ctx context.Context, ln net.Listener) error

// Peer is who is on the other end of a connection (LOCAL_PEERCRED, LOCAL_PEERPID).
type Peer struct{ UID, PID int }

func PeerOf(c net.Conn) (Peer, error)
```

```go
// package wispd (app/wispd): the daemon's composition root.
package wispd

type Config struct {
	Paths   ctl.Paths
	Build   string
	Launchd bool // started by launchd: no idle exit
	Ready   *os.File // fd 3 from the spawner, or nil
	Now     func() time.Time
	Logf    func(format string, args ...any)
}

// Run is `wisp _daemon`. It returns nil on idle exit and an error carrying
// wire.ExitRestart on drain.
func Run(ctx context.Context, cfg Config) error

// Inline runs the daemon in this process for WISP_NO_DAEMON. It holds the
// instance lock until stop is called.
func Inline(ctx context.Context, cfg Config) (c *client.Client, stop func() error, err error)
```

```go
// package command: the thin hook handler.

// RunClaudeHook is `wisp hook claude <event>`: post the event with a 30 ms
// deadline, or spool it and kick the daemon. Always exits 0.
func RunClaudeHook(args []string)
```

### Logging

- `logs/wispd.log`, opened by the daemon at start, with stderr pointed at it, so a panic's stack lands there. It rotates at 10 MB, keeping 3 files.
- Each line carries the epoch, so lines from two daemon lifetimes can be told apart.
- `wisp daemon status` prints `wispd.json`, the state from `Probe`, the spool length, open runs, and the last 10 log lines. `wisp daemon log` follows the log.
- A failed `Ensure` prints the end of the log, as Bazel does on a startup crash.

## Open questions

- **Should status hooks be `async: true` in Claude Code's settings?** The agent would never wait for them. Ordering is already handled by `At` on the daemon side. But `UserPromptSubmit` must stay synchronous to return its title, and nobody has measured how Claude Code schedules many async hooks. At about 4 ms each, synchronous seems fine for a first version.
- **Is the 30 ms hook deadline right?** It is about 100 times the expected round trip, and short enough that an agent never notices. A daemon that is busy in a long SQLite transaction will push events to the spool more often than needed. The inbox insert must stay a tiny transaction of its own, separate from applying the event.
- **Should the daemon re-execute itself on upgrade instead of exiting?** Keeping the listening socket and the lock across `syscall.Exec` would close the gap during which hooks spool. Go marks every file descriptor close-on-exec, so it needs a flag cleared on two descriptors and the listener rebuilt from fd 3. Exit-and-restart is simpler, and the spool covers the gap. Revisit if the gap shows up as missed notifications.
- **Do reads in the CLI go through the daemon, or straight to SQLite?** Through the daemon keeps one path and lets it answer from memory. Direct read-only access would keep `wisp list` working when the daemon can't start, without inline mode. Starting with the daemon only, plus inline mode, is the simpler rule.
- **Idle exit or not?** A daemon that exits when nothing is live saves little on a laptop, and makes the first hook after a quiet hour spool and kick. Keeping it running forever under on-demand mode is also reasonable.
- **Does the `_hook` router need the daemon at all?** It reads task membership from the database today (`task.Members`). Keeping it in-process means it still opens SQLite read-only. That's safe under WAL, but it's a second reader that must handle the daemon's migrations. Moving the lookup to `GET /v1/tasks/by-cwd` with the same 30 ms budget, falling back to the direct read, is the alternative.
