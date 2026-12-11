# Who is calling: telling the user from an agent at wispd's socket

Date: 2026-12-10. Read the kernel and library sources for peer credentials on macOS and Linux, tailscale's LocalAPI identity code, the CLIs that find their window or pane through the environment (ssh-agent, gpg-agent, Docker, VS Code, kitty, WezTerm, zellij, tmux, Emacs), the identity Claude Code and omp give the processes they start, and three designs for scoped tokens (Macaroons, Kubernetes bound service account tokens, GitHub Actions' `GITHUB_TOKEN`). The goal is a design for how `wispd` decides whether a request comes from the user, from an agent (and which agent and task), or from a hook. wisp stays on tmux for good, so the design uses tmux where tmux gives better evidence than the environment does.

Companion notes: [A daemon with thin clients](2026-12-10-daemon-and-clients.md) (the daemon this note plugs into), [A map of wisp as it is today](2026-12-09-wisp-domain-map.md).

## Question

`wispd` will own SQLite, and every `wisp` command, hook and the picker will become a client on `~/.local/state/wisp/wispd.sock`. Agents call the same `wisp` binary as the user, as the same OS user. wisp has agent rules: an agent may not archive, rename, resume, migrate or remove a whole task, use `--force`, open the picker, or set another task's outcome line. It may act only on its own task. So the daemon has to answer, for every request:

1. Is this the user, or an agent?
2. If an agent: which agent, of which kind (Claude Code, omp), in which task?
3. If a hook: which agent's hook is it?

wisp will stay on tmux, so the answer may use tmux: `$TMUX_PANE`, a pane's first process (`#{pane_pid}`) and terminal (`#{pane_tty}`), and per-pane environment variables. The threat is mistakes and over-eager agents, not an attacker. But forging the user must not be as easy as copying a command the user ran.

## Terms

Each term is defined once here and used with this meaning below.

- **Peer credentials**: the user ID and process ID of the process at the other end of a Unix socket, as the kernel reports them. (Same meaning as in the companion note.)
- **Harness**: the program that runs an agent and starts its tool calls and hooks: Claude Code, omp.
- **Ancestry**: the chain of parent processes from the calling process up to `launchd` (PID 1).
- **Process evidence**: facts the daemon reads from the kernel about the caller and its ancestry: PID, start time, `argv[0]`, controlling terminal, process group. A caller can't change these about its ancestors.
- **Locator**: an environment variable that says *where* a process runs (a socket path, a pane ID). It's a hint, not proof: anyone can set it.
- **Agent token**: a secret, per agent, that wisp puts in the environment of that agent's harness process only. Its children (tool calls, hooks) inherit it.
- **Agent record**: the daemon's row for one agent: ID, kind, task, pane, the harness process it's bound to, and the hash of its current token.
- **Attended**: the request comes from a process in the foreground of a terminal that belongs to a pane, which is what a command typed by the user looks like.
- **Actor**: the daemon's answer: user or agent, plus agent ID, kind, task and pane. The name matches `event.Actor` in wisp today.

## Method

Shallow clones, read as data and never built or run. Links are pinned to the commit read.

| Project | Why it's here | Commit |
|---|---|---|
| [apple-oss-distributions/xnu](https://github.com/apple-oss-distributions/xnu/tree/f6217f891ac0bb64f3d375211650a4c1ff8ca1ea) | What `LOCAL_PEERCRED`, `LOCAL_PEERPID`, `LOCAL_PEEREPID` and `LOCAL_PEERTOKEN` return, and when | `f6217f8` |
| [golang/sys](https://github.com/golang/sys/tree/338d5ca5759638141e19201ed50f3e0497538d97) | What Go exposes | `338d5ca` |
| [tailscale/peercred](https://github.com/tailscale/peercred/tree/35a0c7bd7edcd37323f9dc391a826dca04242346) | Peer credentials for a `net.Conn` | `35a0c7b` |
| [tailscale/tailscale](https://github.com/tailscale/tailscale/tree/e5d2d6db71338a1c600b68658c281e4ee1f39adc) | `ipnauth.ConnIdentity`, the actor, permissions, the macOS token | `e5d2d6d` |
| [openssh/openssh-portable](https://github.com/openssh/openssh-portable/tree/0b7ebf7749a68badb2ef4f85ee7d645780d9ef2d) | `SSH_AUTH_SOCK`, confirmation, session binding | `0b7ebf7` |
| [gpg/gnupg](https://github.com/gpg/gnupg/tree/6e43bd7e53f600b0ec5f1398aa304668cf3bb26d) | `GPG_AGENT_INFO` removed, `GPG_TTY` | `6e43bd7` |
| [docker/cli](https://github.com/docker/cli/tree/5e7b585d539ef4051491c48628f5f02a659209b5) | `DOCKER_CONTEXT`, `DOCKER_HOST` | `5e7b585` |
| [microsoft/vscode](https://github.com/microsoft/vscode/tree/8210c003220377e2407ebfb7c1f0850f692cc8d0) | `VSCODE_IPC_HOOK_CLI`, one socket per window | `8210c00` |
| [kovidgoyal/kitty](https://github.com/kovidgoyal/kitty/tree/464f43ba2b4eaebe0c54d4b1504510dc99436402) | `KITTY_LISTEN_ON`, per-window socket, scoped passwords | `464f43b` |
| [wezterm/wezterm](https://github.com/wezterm/wezterm/tree/b3ad8bfe8d733c12059e79cb1788d9debc0802ec) | `WEZTERM_PANE`, `WEZTERM_UNIX_SOCKET` | `b3ad8bf` |
| [zellij-org/zellij](https://github.com/zellij-org/zellij/tree/c4a9d7f03fc02bb727d438d1eae6a39932542f35) | `ZELLIJ_PANE_ID`, `ZELLIJ_SESSION_NAME` | `c4a9d7f` |
| [tmux/tmux](https://github.com/tmux/tmux/tree/266b9517f2f611b11e7e8c9dbbbd9913ae3586fd) | `$TMUX`, `$TMUX_PANE`, finding the current pane by terminal | `266b951` |
| [emacs-mirror/emacs](https://github.com/emacs-mirror/emacs/tree/9911538f5f5b47785f2c2125922bd9e3379279b9) | `server.el` auth key, client-supplied context | `9911538` |
| [can1357/oh-my-pi](https://github.com/can1357/oh-my-pi/tree/8cca4056af828f2a31645c0509a8e83a7501e81c) | What omp puts in its tool calls' environment | `8cca405` |
| [superfly/macaroon](https://github.com/superfly/macaroon/tree/4dca10bdb43e3ac467a065b9d2755c1413b6e7eb) | Macaroons in Go, in production at Fly.io | `4dca10b` |
| [kubernetes/enhancements](https://github.com/kubernetes/enhancements/tree/880183cf97e9b175f6c22e454085a88c54959165) | KEP-1205 bound service account tokens, KEP-4193 | `880183c` |
| wisp (private, `yfarge/wisp`) | How it decides the actor today | `1e4fc40` |

Docs read on 2026-12-09, which have no commits to pin: Claude Code's [hooks](https://code.claude.com/docs/en/hooks), [environment variables](https://code.claude.com/docs/en/env-vars) and [cross-session messaging](https://code.claude.com/docs/en/cross-session-messaging); GitHub's [`GITHUB_TOKEN`](https://docs.github.com/en/actions/concepts/security/github_token) and [authenticating with it](https://docs.github.com/en/actions/tutorials/authenticate-with-github_token); Linux's [unix(7)](https://man7.org/linux/man-pages/man7/unix.7.html) (man-pages 6.19); the [`SO_PEERPIDFD` patch series](https://lore.kernel.org/lkml/20230524081933.44dc8bea@kernel.org/T/).

**Measured here** (Apple Silicon, macOS, Go 1.27.3, `golang.org/x/sys` v0.49.0, a throwaway program in the scratchpad, 2,000 runs):

| Operation | p50 | p99 |
|---|---|---|
| `LOCAL_PEERCRED` plus `LOCAL_PEERPID` on an accepted connection | 0.6 µs | 1.8 µs |
| Walk the peer's ancestry to `launchd` with `sysctl kern.proc.pid` (6 processes) | 52 µs | 99 µs |

**Observed here** (Claude Code 2.1.341, inside tmux). The process tree of a Bash tool call, with the kernel's fields:

| Process | `p_comm` (kernel) | `argv[0]` | Controlling terminal | Foreground group of that terminal |
|---|---|---|---|---|
| the Bash tool's shell | `zsh` | `/bin/zsh` | none | — |
| Claude Code | `2.1.340` | `claude` | the pane's tty | Claude Code's own group |
| the pane's login shell | `zsh` | `-zsh` | the pane's tty | Claude Code's group |
| tmux server | `tmux` | `tmux` | none | — |

Two things follow. Claude Code starts each tool call in a new session with no controlling terminal (`ps` shows state `Ss` and tty `??`), so a tool call is never in a terminal's foreground. And the kernel's short name for the native Claude Code binary is its version, `2.1.340`, because the binary lives at `~/.local/share/claude/versions/2.1.340`. Only `argv[0]` says `claude`.

A second test: macOS hides the environment of Apple-signed binaries from other processes of the same user. `ps -E` showed a test variable for an ad-hoc-signed copy of `/bin/sleep` and not for `/bin/sleep` itself. So the daemon can read the environment of `wisp` and of Claude Code, but not of `zsh`, `bash` or `env` in between. omp's source says the same: "macOS hides the environment of Apple-signed binaries" ([session-processes.ts L1-14](https://github.com/can1357/oh-my-pi/blob/8cca4056af828f2a31645c0509a8e83a7501e81c/packages/coding-agent/src/exec/session-processes.ts#L1-L14)).

**wisp today** decides the actor in the client: `isAgent` (`command/actor.go:16`) is `os.Getenv("CLAUDECODE") == "1"`, and `currentActor` reads `$TMUX_PANE`, asks tmux for the pane's `@ws_pane` option and looks the task up in SQLite. The `ps -A` walks live elsewhere: `processParents` for status (`command/status.go:518`) and `processes` for restore (`command/restore.go:33`). omp agents aren't detected at all, because omp doesn't set `CLAUDECODE`. Agents start either when the user types `claude` in a pane's shell, or when restore types `claude --resume <id>` into the pane with `send-keys` (`startAgents`, `command/restore.go:540`). Either way the agent runs *under the pane's shell*, which matters for where a token can go.

## Summary

**Peer credentials say which user, and which process, but not which role.** macOS gives the user ID (`LOCAL_PEERCRED`, captured at `connect`), the PID of the last process that used the socket (`LOCAL_PEERPID`), and an audit token that includes a PID version, which changes on every `fork` and `exec` (`LOCAL_PEERTOKEN`). Linux gives a PID captured at `connect` (`SO_PEERCRED`) and, since 6.5, a race-free pidfd (`SO_PEERPIDFD`). Go's `golang.org/x/sys/unix` has typed helpers for the first two on macOS and none for the audit token. tailscale reads the user ID and PID once per connection and builds an actor from them. Its own TODO says the PID alone is unsafe and that it should use PID plus start time. From the PID the daemon can read the caller's whole ancestry in about 50 µs.

**Every terminal and multiplexer puts a locator in the environment, and none treats it as proof.** tmux (`TMUX_PANE`), WezTerm (`WEZTERM_PANE`), zellij (`ZELLIJ_PANE_ID`), Docker (`DOCKER_CONTEXT`) and ssh-agent (`SSH_AUTH_SOCK`) use it to pick a default target. tmux first matches the client's terminal to a pane's terminal and only then falls back to `TMUX_PANE`. Two designs carry something closer to a capability: VS Code gives each window its own socket with a random path, and kitty can give one window a private socket pair as an inherited file descriptor, plus passwords that allow only listed actions. kitty's docs say outright that the window a socket request claims "is specified by the client and so is not trusted".

**Claude Code already ships wisp's problem, solved one way.** Each session binds an inbox socket and exports a per-session token, `CLAUDE_CODE_MESSAGING_TOKEN`, to its hooks and Bash commands. It accepts a message as its own child's either by process evidence or, when that is missing (on macOS once the sender has exited), by the token. It also sets `CLAUDECODE=1`, `CLAUDE_CODE_SESSION_ID`, `CLAUDE_PID` and `CLAUDE_CODE_CHILD_SESSION=1` in tool calls and hooks, gives hooks `session_id` on stdin, and lets a `SessionStart` hook add variables to every later Bash command through `CLAUDE_ENV_FILE`. omp tags every tool call with `OMP_BASH_SESSION=<session>@<pid>`.

**Scoped tokens bind to an object, not to a time.** Kubernetes binds a token to a Pod, and the token is valid only while that Pod exists. `GITHUB_TOKEN` is created per job, scoped to one repository, and expires when the job ends. Macaroons let anyone add restrictions to a token without the issuer, which wisp doesn't need: it has one issuer and one verifier, and no delegation.

**The design for wisp in one paragraph.** The daemon decides the actor; the client never sends it. For every connection it reads peer credentials and walks the caller's ancestry. A request is an *agent's* if it carries an agent token (valid or not), or if any ancestor is a harness process. It is the *user's* only when neither is true. An agent token only ever restricts, so a leaked or forged token can't make anyone more powerful, and a missing token can't make an agent the user as long as it is still under its harness. Which agent it is comes from the ancestry when an ancestor is a registered harness process (bound by PID and start time), else from the token, and the task comes from the agent record. Tokens are random, `wa1.<agent-id>.<secret>`, stored in SQLite as a hash, sent in a `Wisp-Agent` header and carried in `WISP_AGENT`. They go into the harness process only, never into a pane, because a pane's shell is the user's. wisp starts agents through `wisp agent <kind> -- <args>`, which registers the agent, sets `WISP_AGENT` and `exec`s the harness. An agent the user starts by hand is registered by its `SessionStart` hook, which writes the token to `CLAUDE_ENV_FILE`. Hooks are known by ancestry. The pane comes from tmux, not from the client: the daemon keeps a table of every pane's first process (`#{pane_pid}`) and terminal (`#{pane_tty}`), and the pane whose first process is in the caller's ancestry is the caller's pane. `$TMUX_PANE` is only a hint for callers that have left that ancestry. The same table answers "attended": the caller is in the foreground of a pane's terminal. Restore issues a new secret for the same agent ID. The known gap: an agent that unsets its token *and* detaches from its harness, or asks tmux to run a command for it (`run-shell`, `new-window`, `send-keys`), looks like the user.

## 1. Peer credentials on Unix sockets

### macOS: four socket options, with different timing

[un.h L88-93](https://github.com/apple-oss-distributions/xnu/blob/f6217f891ac0bb64f3d375211650a4c1ff8ca1ea/bsd/sys/un.h#L88-L93) defines them at level `SOL_LOCAL`:

```c
#define LOCAL_PEERCRED          0x001           /* retrieve peer credentials */
#define LOCAL_PEERPID           0x002           /* retrieve peer pid */
#define LOCAL_PEEREPID          0x003           /* retrieve eff. peer pid */
#define LOCAL_PEERUUID          0x004           /* retrieve peer UUID */
#define LOCAL_PEEREUUID         0x005           /* retrieve eff. peer UUID */
#define LOCAL_PEERTOKEN         0x006           /* retrieve peer audit token */
```

What each returns, from [`uipc_ctloutput`, uipc_usrreq.c L826-925](https://github.com/apple-oss-distributions/xnu/blob/f6217f891ac0bb64f3d375211650a4c1ff8ca1ea/bsd/kern/uipc_usrreq.c#L826-L925):

- **`LOCAL_PEERCRED`** returns a `struct xucred` (user ID and groups) copied "from its process structure at the time of connect() (which is now)" ([L1426-1434](https://github.com/apple-oss-distributions/xnu/blob/f6217f891ac0bb64f3d375211650a4c1ff8ca1ea/bsd/kern/uipc_usrreq.c#L1426-L1434)). `getpeereid(3)` is the libc wrapper; tmux and ssh-agent use it.
- **`LOCAL_PEERPID`** returns the peer socket's `last_pid`, which the kernel updates to "pid of most recent accessor" on each send, receive or connect ([socketvar.h L226](https://github.com/apple-oss-distributions/xnu/blob/f6217f891ac0bb64f3d375211650a4c1ff8ca1ea/bsd/sys/socketvar.h#L226), [`so_update_last_owner_locked`, uipc_socket.c L399-420](https://github.com/apple-oss-distributions/xnu/blob/f6217f891ac0bb64f3d375211650a4c1ff8ca1ea/bsd/kern/uipc_socket.c#L399-L420)). It is not fixed at connect time. If a client hands its socket to a child, the PID changes to the child's.
- **`LOCAL_PEEREPID`** returns the "effective" PID, which differs only for sockets marked delegated (`SOF_DELEGATED`), where a system daemon acts for an app. For two plain processes it equals `LOCAL_PEERPID`.
- **`LOCAL_PEERTOKEN`** looks up the `last_pid` process at the time of the call and returns its audit token ([L900-925](https://github.com/apple-oss-distributions/xnu/blob/f6217f891ac0bb64f3d375211650a4c1ff8ca1ea/bsd/kern/uipc_usrreq.c#L900-L925)). The token's eight words are audit user, effective user and group, real user and group, PID, audit session, and the PID version ([kern_prot.c L1656-1663](https://github.com/apple-oss-distributions/xnu/blob/f6217f891ac0bb64f3d375211650a4c1ff8ca1ea/bsd/kern/kern_prot.c#L1656-L1663)). The PID version is a new counter value on every `fork` ([kern_fork.c L978](https://github.com/apple-oss-distributions/xnu/blob/f6217f891ac0bb64f3d375211650a4c1ff8ca1ea/bsd/kern/kern_fork.c#L978)) and every `exec` ([kern_exec.c L7099-7102](https://github.com/apple-oss-distributions/xnu/blob/f6217f891ac0bb64f3d375211650a4c1ff8ca1ea/bsd/kern/kern_exec.c#L7099-L7102)), so PID plus PID version names one program image and can't be reused.

### Linux

`SO_PEERCRED` "returns the credentials of the peer process connected to this socket … those that were in effect at the time of the call to connect(2), listen(2), or socketpair(2)" ([unix(7)](https://man7.org/linux/man-pages/man7/unix.7.html)). The PID is captured once and can be reused after the client exits. `SO_PEERPIDFD` (Linux 6.5) returns a pidfd for the peer, "a direct analog of SO_PEERCRED" that can't point at a reused PID ([patch series](https://lore.kernel.org/lkml/20230524081933.44dc8bea@kernel.org/T/)). On Linux the daemon can also read any same-user process's `/proc/<pid>/environ`; macOS has no equivalent for Apple-signed binaries (above).

### What Go exposes

In `golang.org/x/sys/unix`:

- `GetsockoptXucred(fd, unix.SOL_LOCAL, unix.LOCAL_PEERCRED)` returns `*Xucred` ([syscall_darwin.go L487-494](https://github.com/golang/sys/blob/338d5ca5759638141e19201ed50f3e0497538d97/unix/syscall_darwin.go#L487-L494)).
- `GetsockoptInt(fd, unix.SOL_LOCAL, unix.LOCAL_PEERPID)` returns the PID. All six constants are defined ([zerrors_darwin_arm64.go L935-940](https://github.com/golang/sys/blob/338d5ca5759638141e19201ed50f3e0497538d97/unix/zerrors_darwin_arm64.go#L935-L940)).
- **No helper for `LOCAL_PEERTOKEN`.** `GetsockoptString` would read 32 bytes but cuts at the first zero byte ([syscall_bsd.go L312-320](https://github.com/golang/sys/blob/338d5ca5759638141e19201ed50f3e0497538d97/unix/syscall_bsd.go#L312-L320)), and an audit token is full of zeros. Reading it needs a raw `getsockopt` call.
- `SysctlKinfoProc("kern.proc.pid", pid)` returns a `KinfoProc` with the parent PID, process group, controlling terminal (`Tdev`), the terminal's foreground group (`Tpgid`), the start time (`P_starttime`) and the 16-byte `P_comm` ([syscall_darwin.go L503-518](https://github.com/golang/sys/blob/338d5ca5759638141e19201ed50f3e0497538d97/unix/syscall_darwin.go#L503-L518), [ztypes_darwin_arm64.go L742-817](https://github.com/golang/sys/blob/338d5ca5759638141e19201ed50f3e0497538d97/unix/ztypes_darwin_arm64.go#L742-L817)). `argv[0]` and the environment come from `SysctlRaw("kern.procargs2", pid)`.
- Linux: `GetsockoptUcred(fd, SOL_SOCKET, SO_PEERCRED)` ([syscall_linux.go L1293](https://github.com/golang/sys/blob/338d5ca5759638141e19201ed50f3e0497538d97/unix/syscall_linux.go#L1293)); `SO_PEERPIDFD` is defined ([zerrors_linux_amd64.go L376](https://github.com/golang/sys/blob/338d5ca5759638141e19201ed50f3e0497538d97/unix/zerrors_linux_amd64.go#L376)) and read with `GetsockoptInt`.

### tailscale: identity per connection, permissions per actor

- `peercred.Get` reads `LOCAL_PEERCRED` and `LOCAL_PEERPID` inside `raw.Control` ([peercred_darwin.go L29-62](https://github.com/tailscale/peercred/blob/35a0c7bd7edcd37323f9dc391a826dca04242346/peercred_darwin.go#L29-L62)).
- `ipnauth.ConnIdentity` "represents the owner of a localhost TCP or unix socket connection connecting to the LocalAPI": the connection, whether it's a Unix socket, and the peer credentials ([ipnauth.go L59-73](https://github.com/tailscale/tailscale/blob/e5d2d6db71338a1c600b68658c281e4ee1f39adc/ipn/ipnauth/ipnauth.go#L59-L73), [ipnauth_unix_creds.go L18-31](https://github.com/tailscale/tailscale/blob/e5d2d6db71338a1c600b68658c281e4ee1f39adc/ipn/ipnauth/ipnauth_unix_creds.go#L18-L31)).
- The server builds an actor in `ConnContext`, once per connection, and stores it in the request context ([ipnserver/actor.go L42-73](https://github.com/tailscale/tailscale/blob/e5d2d6db71338a1c600b68658c281e4ee1f39adc/ipn/ipnserver/actor.go#L42-L73), [L178-195](https://github.com/tailscale/tailscale/blob/e5d2d6db71338a1c600b68658c281e4ee1f39adc/ipn/ipnserver/actor.go#L178-L195)). The client ID is the PID, with this TODO: "we should use a 2-tuple (PID + StartTime) or a 3-tuple (PID + StartTime + UID) to identify the client process. This helps prevent security issues where a terminated client process's PID could be reused by a different process."
- Permissions are two booleans, read and write, set from the actor before the handler runs ([server.go L205-222](https://github.com/tailscale/tailscale/blob/e5d2d6db71338a1c600b68658c281e4ee1f39adc/ipn/ipnserver/server.go#L205-L222), [`Permissions`, L336-355](https://github.com/tailscale/tailscale/blob/e5d2d6db71338a1c600b68658c281e4ee1f39adc/ipn/ipnserver/server.go#L336-L355)). Each mutating handler checks `PermitWrite` itself.
- Where peer credentials don't work (the sandboxed macOS app), tailscale uses a token instead: a `sameuserproof-<port>-<token>` file that only the right users can read, sent as an HTTP basic-auth password and compared in constant time ([safesocket_darwin.go L93-99](https://github.com/tailscale/tailscale/blob/e5d2d6db71338a1c600b68658c281e4ee1f39adc/safesocket/safesocket_darwin.go#L93-L99), [localapi.go L209-213](https://github.com/tailscale/tailscale/blob/e5d2d6db71338a1c600b68658c281e4ee1f39adc/ipn/localapi/localapi.go#L209-L213), [L261-273](https://github.com/tailscale/tailscale/blob/e5d2d6db71338a1c600b68658c281e4ee1f39adc/ipn/localapi/localapi.go#L261-L273)). On macsys there are two: a read-write token readable only by admins and a read-only token readable by anyone. "Which token a user can read is what decides their access."

### PID reuse

Every project that keys on a PID worries about it: tailscale's TODO above, Bazel's PID file comment ("since PIDs can be reused"), Colima's `kill -0` (companion note). wisp's restore already compares `ps -o lstart` start times so "a reused pid isn't mistaken for the agent that had it" (`command/restore.go:55`). For the daemon, the rules are:

- Read the peer's PID and its start time in `ConnContext`, as early as possible. The client is blocked waiting for the reply, so its PID can't be reused while the request runs. The window is between the client's `connect` and the daemon's `sysctl`, and only matters if the client exits in it, in which case there is no request to answer.
- Store processes as PID plus start time everywhere (agent records, ancestry), and compare both. macOS hands out PIDs in increasing order up to 99,999 before wrapping, so a reused PID with the same start time to the microsecond doesn't happen in practice.
- `LOCAL_PEERPID` is the last process that touched the socket. wisp's clients are Go processes, which open every socket close-on-exec, so the connecting process is the one that sends.
- The audit token's PID version is the exact answer, but needs a raw `getsockopt` in Go. Start time is good enough here.

## 2. Locators and tokens passed by environment

### ssh-agent and gpg-agent: the socket is the only thing

`ssh` finds the agent through `SSH_AUTH_SOCK` ([authfd.c L128](https://github.com/openssh/openssh-portable/blob/0b7ebf7749a68badb2ef4f85ee7d645780d9ef2d/authfd.c#L128)). The agent checks only the peer's user ID (companion note). It has no idea which terminal a request came from. Its answer to "should this caller use this key" is to ask the human: keys added with `ssh-add -c` "should be subject to confirmation before being used", through `ssh-askpass` ([ssh-add.1 L103-109](https://github.com/openssh/openssh-portable/blob/0b7ebf7749a68badb2ef4f85ee7d645780d9ef2d/ssh-add.1#L103-L109)). The `session-bind@openssh.com` extension binds an agent connection to one SSH session, proved by the server's host-key signature, so a forwarded agent can restrict keys to destinations ([PROTOCOL.agent L6-30](https://github.com/openssh/openssh-portable/blob/0b7ebf7749a68badb2ef4f85ee7d645780d9ef2d/PROTOCOL.agent#L6-L30)). That proof comes from outside the client, which is the property wisp wants from process evidence.

GnuPG dropped its locator variable in 2.1: "Removed the GPG_AGENT_INFO related code. GnuPG does now always use a fixed socket name in its home directory" ([NEWS L4004-4005](https://github.com/gpg/gnupg/blob/6e43bd7e53f600b0ec5f1398aa304668cf3bb26d/NEWS#L4004-L4005)). What's left is `GPG_TTY`, which the client sets so the agent knows where to show its PIN prompt: "You should always add the following lines to your .bashrc … `GPG_TTY=$(tty)`" ([gpg-agent.texi L96-103](https://github.com/gpg/gnupg/blob/6e43bd7e53f600b0ec5f1398aa304668cf3bb26d/doc/gpg-agent.texi#L96-L103)). The client says which terminal it's on, and the agent believes it.

### Docker contexts: choose an endpoint, not an identity

The CLI picks its daemon from `--context`, then `DOCKER_CONTEXT`, then the config file, with `DOCKER_HOST` overriding all for backward compatibility ([cli.go L419-433](https://github.com/docker/cli/blob/5e7b585d539ef4051491c48628f5f02a659209b5/cli/command/cli.go#L419-L433)). Access is the socket file's group. Nothing tells the daemon who is calling beyond that.

### VS Code: one socket per window, path in the environment

When a window's extension host is remote, it creates a CLI server on a random socket and puts its path in its own environment: `process.env['VSCODE_IPC_HOOK_CLI'] = cliServer.ipcHandlePath` ([extHostExtensionService.ts L161-165](https://github.com/microsoft/vscode/blob/8210c003220377e2407ebfb7c1f0850f692cc8d0/src/vs/workbench/api/node/extHostExtensionService.ts#L161-L165)). The path is a UUID under the temp folder ([`createRandomIPCHandle`, ipc.net.ts L745-755](https://github.com/microsoft/vscode/blob/8210c003220377e2407ebfb7c1f0850f692cc8d0/src/vs/base/parts/ipc/node/ipc.net.ts#L745-L755)). Integrated terminals strip `VSCODE_*` variables but keep this one ([terminalEnvironment.ts L297](https://github.com/microsoft/vscode/blob/8210c003220377e2407ebfb7c1f0850f692cc8d0/src/vs/workbench/contrib/terminal/common/terminalEnvironment.ts#L297)). So `code file.txt` typed in a terminal reaches *that* window's server ([server.cli.ts L21-26](https://github.com/microsoft/vscode/blob/8210c003220377e2407ebfb7c1f0850f692cc8d0/src/vs/server/node/server.cli.ts#L21-L26)). The socket path is the window's identity. Anyone who reads the variable can use it.

### kitty: a private socket per window, and passwords with scopes

kitty sets `KITTY_PID`, `KITTY_PUBLIC_KEY`, `KITTY_WINDOW_ID` and, when remote control is on, `KITTY_LISTEN_ON` in each window's environment ([child.py L556-563](https://github.com/kovidgoyal/kitty/blob/464f43ba2b4eaebe0c54d4b1504510dc99436402/kitty/child.py#L556-L563), [tabs.py L1296](https://github.com/kovidgoyal/kitty/blob/464f43ba2b4eaebe0c54d4b1504510dc99436402/kitty/tabs.py#L1296)). Three ideas are worth knowing:

- **A private channel per window.** With `launch --allow-remote-control`, "the `KITTY_LISTEN_ON` environment variable will be set to a dedicated socket pair file descriptor that the process can use for remote control" ([launch.py L170-176](https://github.com/kovidgoyal/kitty/blob/464f43ba2b4eaebe0c54d4b1504510dc99436402/kitty/launch.py#L170-L176)). The descriptor is inherited, not named, so it can't be copied out of a log. Commands that arrive through the window's own terminal are tied to it. For commands over a shared socket, the docs say the target window "is specified by the client and so is not trusted and can be None" ([remote-control.rst L247-251](https://github.com/kovidgoyal/kitty/blob/464f43ba2b4eaebe0c54d4b1504510dc99436402/docs/remote-control.rst#L247-L251)).
- **Scoped passwords.** `remote_control_password "control colors" get-colors set-colors` grants a password only those actions, globs allowed; one can be passed through `KITTY_RC_PASSWORD` ([remote-control.rst L174-205](https://github.com/kovidgoyal/kitty/blob/464f43ba2b4eaebe0c54d4b1504510dc99436402/docs/remote-control.rst#L174-L205)). A window can get its own password with `launch --remote-control-password` ([launch.py L524-536](https://github.com/kovidgoyal/kitty/blob/464f43ba2b4eaebe0c54d4b1504510dc99436402/kitty/launch.py#L524-L536)).
- **Ask on the unknown.** A password not in the config makes kitty "interactively prompt the user to allow or disallow the remote control request" ([L206-210](https://github.com/kovidgoyal/kitty/blob/464f43ba2b4eaebe0c54d4b1504510dc99436402/docs/remote-control.rst#L206-L210)).

The `--allow-remote-control` help is frank about the limit: "any program with the right level of permissions can still write to the pipes of any other program on the same computer".

### WezTerm, zellij, tmux: the pane ID as a default target

- **WezTerm** sets `WEZTERM_PANE` to the pane ID and passes `WEZTERM_UNIX_SOCKET` through ([domain.rs L479-482](https://github.com/wezterm/wezterm/blob/b3ad8bfe8d733c12059e79cb1788d9debc0802ec/mux/src/domain.rs#L479-L482)). `wezterm cli` uses them to pick the instance and "If the `$WEZTERM_PANE` environment variable is set, it will be used" as the target pane; otherwise it takes the focused pane of the most recent client ([cli/index.markdown L6-27](https://github.com/wezterm/wezterm/blob/b3ad8bfe8d733c12059e79cb1788d9debc0802ec/docs/cli/cli/index.markdown#L6-L27)).
- **zellij** sets `ZELLIJ_PANE_ID` on each terminal ([os_input_output_unix.rs L249](https://github.com/zellij-org/zellij/blob/c4a9d7f03fc02bb727d438d1eae6a39932542f35/zellij-server/src/os_input_output_unix.rs#L249)) plus `ZELLIJ` and `ZELLIJ_SESSION_NAME` ([envs.rs L11-20](https://github.com/zellij-org/zellij/blob/c4a9d7f03fc02bb727d438d1eae6a39932542f35/zellij-utils/src/envs.rs#L11-L20)). The CLI reads the pane ID as a plain number ([cli_client.rs L38-40](https://github.com/zellij-org/zellij/blob/c4a9d7f03fc02bb727d438d1eae6a39932542f35/zellij-client/src/cli_client.rs#L38-L40)). When it starts a detached process it removes all three, so the child isn't mistaken for a pane ([commands.rs L197-200](https://github.com/zellij-org/zellij/blob/c4a9d7f03fc02bb727d438d1eae6a39932542f35/src/commands.rs#L197-L200)).
- **tmux** sets `TMUX` to `socket,server-pid,session-index` ([environ.c L282](https://github.com/tmux/tmux/blob/266b9517f2f611b11e7e8c9dbbbd9913ae3586fd/environ.c#L282)) and `TMUX_PANE` to `%<id>` ([spawn.c L416](https://github.com/tmux/tmux/blob/266b9517f2f611b11e7e8c9dbbbd9913ae3586fd/spawn.c#L416)); "The pane ID is passed to the child process of the pane in the TMUX_PANE environment variable" ([tmux.1 L946-948](https://github.com/tmux/tmux/blob/266b9517f2f611b11e7e8c9dbbbd9913ae3586fd/tmux.1#L946-L948)). To find the pane a command came from, tmux first compares the client's terminal name with every pane's terminal, and only falls back to `TMUX_PANE` if none matches ([`cmd_find_inside_pane`, cmd-find.c L81-100](https://github.com/tmux/tmux/blob/266b9517f2f611b11e7e8c9dbbbd9913ae3586fd/cmd-find.c#L81-L100)). That is process evidence before locator. The same facts are open to any program through formats: `pane_pid`, "PID of first process in pane", and `pane_tty`, "Pseudo terminal of pane" ([tmux.1 L7859](https://github.com/tmux/tmux/blob/266b9517f2f611b11e7e8c9dbbbd9913ae3586fd/tmux.1#L7859), [L7877](https://github.com/tmux/tmux/blob/266b9517f2f611b11e7e8c9dbbbd9913ae3586fd/tmux.1#L7877); [format.c L4094](https://github.com/tmux/tmux/blob/266b9517f2f611b11e7e8c9dbbbd9913ae3586fd/format.c#L4094), [L4142](https://github.com/tmux/tmux/blob/266b9517f2f611b11e7e8c9dbbbd9913ae3586fd/format.c#L4142)). wisp already reads `#{pane_pid}` for restore (`command/restore.go:78`). `new-window -e VARIABLE=value` "sets an environment variable for the newly created window" ([tmux.1 L3835-3839](https://github.com/tmux/tmux/blob/266b9517f2f611b11e7e8c9dbbbd9913ae3586fd/tmux.1#L3835-L3839)), which is how a multiplexer carries a per-pane variable. Panes otherwise inherit the session's environment, which `update-environment` refreshes from whichever client attaches ([options-table.c L1373-1383](https://github.com/tmux/tmux/blob/266b9517f2f611b11e7e8c9dbbbd9913ae3586fd/options-table.c#L1373-L1383)).

### Emacs server: the client describes itself

Over a Unix socket, Emacs relies on the socket folder's permissions; `emacsclient` refuses a folder owned by someone else or writable by others ([emacsclient.c L1397](https://github.com/emacs-mirror/emacs/blob/9911538f5f5b47785f2c2125922bd9e3379279b9/lib-src/emacsclient.c#L1397)) and finds the socket through `EMACS_SOCKET_NAME` ([L1840](https://github.com/emacs-mirror/emacs/blob/9911538f5f5b47785f2c2125922bd9e3379279b9/lib-src/emacsclient.c#L1840)). Over TCP it needs `-auth` with a key "randomly generated when the server starts" and kept in a server file ([server.el L144-150](https://github.com/emacs-mirror/emacs/blob/9911538f5f5b47785f2c2125922bd9e3379279b9/lisp/server.el#L144-L150), [L1198-1210](https://github.com/emacs-mirror/emacs/blob/9911538f5f5b47785f2c2125922bd9e3379279b9/lisp/server.el#L1198-L1210)). Everything else the client says about itself: `-env NAME=VALUE`, `-dir`, `-tty` ([L1074-1110](https://github.com/emacs-mirror/emacs/blob/9911538f5f5b47785f2c2125922bd9e3379279b9/lisp/server.el#L1074-L1110)). That's fine for Emacs, where any client may do anything.

## 3. How agent harnesses mark their calls

### Claude Code

**Environment set for tool calls and hooks** ([env-vars](https://code.claude.com/docs/en/env-vars)):

- `CLAUDECODE`: "Set to `1` in subprocesses Claude Code spawns (Bash and PowerShell tools, tmux sessions, hook commands, status line commands, stdio MCP server subprocesses). **IDE extensions also set this in their integrated terminals.**" So a user's own shell in a VS Code terminal has it too.
- `CLAUDE_CODE_CHILD_SESSION`: `1` in Bash, PowerShell and Monitor tool calls, hooks and status line commands, not in MCP servers (v2.1.172+).
- `CLAUDE_CODE_SESSION_ID`: the session ID in tool calls, hooks and MCP servers; "for Bash, PowerShell, and hooks this matches the `session_id` field in the hook JSON input and is updated on `/clear`."
- `CLAUDE_PID`: "its own process ID in the subprocesses it spawns … Read it from your own scripts to identify or signal the parent Claude Code process deliberately" (v2.1.214+).
- `CLAUDE_CODE_ENTRYPOINT` (`cli` here). Observed but not in the docs: `AI_AGENT=claude-code_2-1-340_agent` and `CLAUDE_CODE_SESSION_ATTENDED=1`.

**Hook input.** Every hook gets JSON on stdin with `session_id`, `transcript_path`, `cwd`, `permission_mode` and `hook_event_name`, plus `agent_id` and `agent_type` inside a subagent ([hooks, common input fields](https://code.claude.com/docs/en/hooks#common-input-fields)). "A hook process inherits the parent environment", except OpenTelemetry variables and anything the scrub removes. `SessionStart` fires with `source` of `startup`, `resume`, `clear`, `compact` or `fork`.

**`CLAUDE_ENV_FILE`.** "SessionStart hooks have access to the `CLAUDE_ENV_FILE` environment variable, which provides a file path where you can persist environment variables for the shell commands Claude runs later in the session" ([hooks, persist environment variables](https://code.claude.com/docs/en/hooks#persist-environment-variables)). Only `SessionStart`, `Setup`, `CwdChanged` and `FileChanged` hooks get it. It affects Bash commands, not later hooks.

**The inbox socket: a per-session token plus process evidence.** This is the closest existing design to what wisp needs ([cross-session messaging, the session's inbox socket](https://code.claude.com/docs/en/cross-session-messaging#the-sessions-inbox-socket)):

- Each session binds a Unix socket restricted to the OS user and exports `CLAUDE_CODE_MESSAGING_SOCKET` and a per-session token, `CLAUDE_CODE_MESSAGING_TOKEN`, to hooks and Bash commands. "Each session exports its own token, never one inherited from a parent session. Settings `env` blocks can't set it."
- "Claude Code delivers a message it verifies came from the session's own child processes … On macOS it can verify that way only while the posting process is still running." When process evidence is missing, "Claude Code instead verifies a child that sent the session's exported `CLAUDE_CODE_MESSAGING_TOKEN` in the auth line that opened its connection."
- "When Claude Code can verify neither way, it treats the message like any other", that is, with fewer rights, never more.

**The subprocess scrub.** With `CLAUDE_CODE_SUBPROCESS_ENV_SCRUB=1`, Claude Code strips credentials from tool calls and hooks, and "recognizes a credential by its variable name or by the shape of its value" (`NPM_TOKEN` and `DB_PASSWORD` go "because the name looks like a credential") ([what the scrub removes](https://code.claude.com/docs/en/env-vars#what-the-subprocess-environment-scrub-removes)). A wisp token in a variable called `WISP_AGENT_TOKEN` would vanish under it.

**The sandbox.** A sandboxed Bash command reaches a Unix socket only if `sandbox.network.allowUnixSockets` or `allowAllUnixSockets` allows it (same page). With the sandbox on, every `wisp` call from an agent fails to reach `wispd.sock` until the socket is allowed.

### omp

omp tags every Bash tool call with `OMP_BASH_SESSION=<session id>@<omp pid>` and `PI_TOOL_CALL_ID` ([bash.ts L1273-1281](https://github.com/can1357/oh-my-pi/blob/8cca4056af828f2a31645c0509a8e83a7501e81c/packages/coding-agent/src/tools/bash.ts#L1273-L1281), [session-processes.ts L26-34](https://github.com/can1357/oh-my-pi/blob/8cca4056af828f2a31645c0509a8e83a7501e81c/packages/coding-agent/src/exec/session-processes.ts#L26-L34)). It uses the tag to find processes a session left behind: "Descendants inherit it across reparenting and `setsid`, so the environment is the membership test (`cmd &`, `(cmd &)`, `nohup cmd &`)". The PID in the tag decides ownership, so a second omp on the same session ID doesn't claim the first one's processes. omp has no documented equivalent of `CLAUDE_ENV_FILE`; its hooks are in-process TypeScript, which could set `process.env` (not verified).

### Scoped tokens for agent sessions

Claude Code's messaging token is the only per-agent-session capability found. It proves membership of one session, nothing finer. The GitHub token below is the nearest widely used model of "one token per unit of automated work, scoped to one resource, gone when the work ends".

## 4. Designs for scoped tokens

### Macaroons

"A Macaroon is a flexible bearer token based on the idea of 'caveats'. A caveat limits what a Macaroon can do … Anybody can add a caveat onto a Macaroon, even if they didn't originally issue it … it's cryptographically impossible to remove any caveat" ([macaroon.go L1-17](https://github.com/superfly/macaroon/blob/4dca10bdb43e3ac467a065b9d2755c1413b6e7eb/macaroon.go#L1-L17)). Each caveat is chained with HMAC-SHA256 ([L41-47](https://github.com/superfly/macaroon/blob/4dca10bdb43e3ac467a065b9d2755c1413b6e7eb/macaroon.go#L41-L47)). Third-party caveats require a discharge from another service, which Fly uses to require a logged-in user. Fly's own README says "We don't think you should use any of this code" ([README](https://github.com/superfly/macaroon/blob/4dca10bdb43e3ac467a065b9d2755c1413b6e7eb/README.md)).

What it buys is attenuation without the issuer. An agent could narrow its own token before handing it to a subagent. wisp has one issuer and one verifier in the same process, and its scope is "this agent's task", which the daemon can look up. A random token looked up in a table does the same with less code, and can be revoked by deleting the row.

### Kubernetes bound service account tokens

The old tokens had three problems: "JWTs are not audience bound", stored in Secrets anyone with read access could take, and "not time bound … valid for as long as the service account exists" ([KEP-1205 L58-76](https://github.com/kubernetes/enhancements/blob/880183cf97e9b175f6c22e454085a88c54959165/keps/sig-auth/1205-bound-service-account-tokens/README.md#L58-L76)). The fix binds each token three ways ([L94-135](https://github.com/kubernetes/enhancements/blob/880183cf97e9b175f6c22e454085a88c54959165/keps/sig-auth/1205-bound-service-account-tokens/README.md#L94-L135)):

- **Audience**: the recipient checks it's named in the token.
- **Time**: `exp`, `nbf`, `iat`. The kubelet rotates a projected token once it is "older than 80 percent of its time to live" ([L329-334](https://github.com/kubernetes/enhancements/blob/880183cf97e9b175f6c22e454085a88c54959165/keps/sig-auth/1205-bound-service-account-tokens/README.md#L329-L334)).
- **Object**: "The name, group, version, kind and uid of the object will be embedded as claims in the issued token. A token bound to an object will only be valid for as long as that object exists." Initially Pods and Secrets.

KEP-4193 adds the node name and a unique ID (`jti`) per token, so an audit log can trace a request back to the `TokenRequest` that issued its token ([KEP-4193 L148-176](https://github.com/kubernetes/enhancements/blob/880183cf97e9b175f6c22e454085a88c54959165/keps/sig-auth/4193-bound-service-account-token-improvements/README.md#L148-L176)). The token is delivered as a file the kubelet writes into the Pod, not an environment variable, so rotation doesn't need a restart.

For wisp, the object is the agent record. Binding the token to it, and the record to the harness process by PID and start time, gives "valid only while that agent exists" without clocks.

### GitHub Actions' `GITHUB_TOKEN`

"At the start of each workflow job, GitHub automatically creates a unique `GITHUB_TOKEN` secret … The `GITHUB_TOKEN` expires when the job finishes or after its effective maximum lifetime … The token's permissions are limited to the repository that contains your workflow" ([GITHUB_TOKEN](https://docs.github.com/en/actions/concepts/security/github_token)). The `permissions` key narrows it per workflow or per job ([authenticating](https://docs.github.com/en/actions/tutorials/authenticate-with-github_token)). Steps get it only when the workflow passes it, through `${{ secrets.GITHUB_TOKEN }}` into `env` or `with`. Events the token causes, apart from `workflow_dispatch` and `repository_dispatch`, "do not create workflow runs at all" ([events that trigger workflows](https://docs.github.com/en/actions/reference/workflows-and-actions/events-that-trigger-workflows)): automation can't trigger more automation.

The mapping to wisp is direct: one token per agent session (job), scoped to one task (repository), with a fixed set of permissions (the agent rules), dead when the agent ends.

## Comparison

| | How a caller says where it is | What the server trusts | Proof against copying | Scope |
|---|---|---|---|---|
| ssh-agent | `SSH_AUTH_SOCK` | peer user ID | none; `ssh-add -c` asks the human per use | per key, per destination with session binding |
| gpg-agent | fixed socket; `GPG_TTY` | socket folder | none | — |
| Docker | `DOCKER_CONTEXT`, `DOCKER_HOST` | socket file group | none | all or nothing |
| tailscaled | fixed socket | peer user ID and PID per connection; token on sandboxed macOS | the token file's permissions | read or read-write |
| VS Code | `VSCODE_IPC_HOOK_CLI`, one random socket per window | knowing the path | none once the path is read | one window |
| kitty | `KITTY_LISTEN_ON`, `KITTY_WINDOW_ID` | the window's own socket pair or terminal; else password | inherited descriptor can't be copied from text | per password: listed actions |
| WezTerm | `WEZTERM_PANE`, `WEZTERM_UNIX_SOCKET` | socket permissions | none | all |
| zellij | `ZELLIJ_PANE_ID`, `ZELLIJ_SESSION_NAME` | socket permissions | none | all |
| tmux | `TMUX`, `TMUX_PANE` | peer user ID plus access list; pane found by terminal first | terminal match beats the variable | all, or read-only per user |
| Emacs | `EMACS_SOCKET_NAME`; `-tty`, `-env` | socket folder; auth key on TCP | none | all |
| Claude Code inbox | `CLAUDE_CODE_MESSAGING_SOCKET` | process evidence, else the per-session token | process evidence while the sender lives | own-child messages skip inbound controls |
| omp | `OMP_BASH_SESSION` | — (omp reads it, nothing checks it) | — | — |
| Kubernetes | projected token file | signed token, bound to a Pod | dies with the Pod | audience, verbs from RBAC |
| GitHub Actions | `secrets.GITHUB_TOKEN` | signed token | expires with the job | one repository, `permissions` |

## Pitfalls

1. **A pane is the user's shell before it's an agent's.** wisp's agents run under the pane's shell: the user types `claude`, or restore types `claude --resume` with `send-keys`. A token set when the pane is created (tmux `-e`, `WEZTERM_PANE`-style) lands in the user's shell, and every command the user types there looks like the agent's. The token belongs in the harness process only.
2. **`CLAUDECODE=1` isn't an agent signal.** The docs say IDE extensions set it in integrated terminals. Today's `isAgent` would refuse a user's `wisp archive` typed in a VS Code terminal. It also misses omp entirely.
3. **Absence of a token must not mean "user" by itself.** The harness's scrub can remove it, a `SessionStart` hook can fail, and an agent can run `env -u WISP_AGENT wisp archive`. Claude Code's inbox rule is the right shape: when it can't verify, it gives *fewer* rights.
4. **The kernel's short name lies about Claude Code.** `p_comm` is the version file's name (`2.1.340`). Match harnesses by `argv[0]` or executable path, from `kern.procargs2`.
5. **macOS hides the environment of Apple-signed binaries.** The daemon can't read `zsh`'s, `bash`'s or `env`'s environment. Ancestry checks must rely on process identity (PID, start time, `argv[0]`), not on the environment of each ancestor.
6. **Ancestry breaks when a shell exits.** `wisp … &` inside a tool call is reparented to `launchd` when the tool call's shell exits. omp's comment lists the forms: `cmd &`, `(cmd &)`, `nohup cmd &`. The token survives reparenting; ancestry doesn't. Each covers the other's gap.
7. **tmux runs commands for anyone.** An agent can run `tmux run-shell 'wisp archive x'`, `tmux new-window 'wisp …'` or `send-keys` into the user's pane. The command then runs under the tmux server or the user's shell, with neither token nor agent ancestry. No daemon-side check can see through this with tmux.
8. **An autostarted daemon inherits its starter's environment.** If a hook under an agent starts `wispd`, the daemon gets `WISP_AGENT`, and every pane it creates then carries that agent's token. The companion note's pitfall 10, with a sharper edge.
9. **tmux copies a client's environment into new sessions.** `tmux new-session` run from an agent's process puts its variables into the session, and every later pane inherits them. wisp already works around this for `CLAUDECODE` (`tmux.KeepAgentOut`, `tmux.withoutAgent`).
10. **Tokens end up in text.** An agent that runs `env` puts its token in the transcript (`~/.claude/projects/…/*.jsonl`), which other agents can read. A daemon that logs headers puts it in `wispd.log`.
11. **Credential scrubs remove token-shaped variables.** Claude Code's scrub matches names like `*_TOKEN` and value shapes. A name that looks like a credential gets the token removed; one that doesn't may still match on its value (not verified).
12. **`LOCAL_PEERPID` is the last user of the socket, and PIDs are reused.** Read it once per connection, pair it with the start time, and compare both (tailscale's TODO).
13. **The Claude Code sandbox blocks Unix sockets.** Sandboxed agents can't reach `wispd.sock` unless `sandbox.network.allowUnixSockets` lists it.
14. **Not every user action has a terminal.** tmux key bindings (`run-shell`), the status line and cron run `wisp` with no controlling terminal and with tmux or `launchd` as the parent. "Has a terminal" can strengthen "user", but can't be required for everything.
15. **`$TMUX_PANE` outlives the pane's process tree.** A process an agent detaches keeps the variable after it's reparented to `launchd`, and anyone can set it. It locates; it doesn't prove. The pane whose `#{pane_pid}` is in the caller's ancestry is proof, and is what tmux's own `cmd_find_inside_pane` prefers (by terminal) over the variable.

## Design for wisp

### Principles

- **The daemon decides the actor.** Clients send hints (token, pane locator, working folder). They never send "I am the user". The `Caller.Actor` field in the companion note's wire types goes away.
- **A token only restricts.** Agents have fewer rights than the user. So the dangerous forgery is not "pretend to be an agent" but "pretend to be the user", which can only be done by *hiding* evidence, never by presenting it. Any agent token, valid or not, makes the caller an agent.
- **Kernel evidence beats what the client says.** When the ancestry names a registered agent, that's the agent, whatever token was sent (tmux's "terminal before `TMUX_PANE`").
- **Bind tokens to an object, not a clock.** A token is valid while its agent record says the agent runs (Kubernetes' object binding, GitHub's per-job token).
- **The pane comes from tmux, checked against the process tree.** The daemon knows every pane's first process and terminal from tmux. The caller's pane is the one whose first process is in the caller's ancestry. `$TMUX_PANE` is a fallback hint, never proof.

### Who is who

| Caller | How the daemon knows |
|---|---|
| The user at a terminal | No agent token, no harness process in the ancestry. *Attended* when the caller's controlling terminal is a pane's terminal and the caller is in that terminal's foreground group; *unattended* otherwise (tmux bindings, status line, cron). |
| An agent | An agent token, or a harness process in the ancestry. Which agent: the registered harness process in the ancestry if any, else the token's agent record. The task comes from the record. |
| A hook | Its ancestry reaches the harness process (hooks are the harness's children), plus `Wisp-Client: hook`. Its `session_id` must match the agent record's session when both are known. |
| The daemon's own children (`_notify`, `_purge`) | Started by the daemon with a clean environment; they are the user's work done on the user's behalf. Inside the daemon, actions carry the actor of the request that caused them. |

### The decision

The daemon resolves the actor once per connection (`ConnContext`, as tailscale does) and caches it for the connection's requests.

| Token (`Wisp-Agent`) | Ancestry | Actor |
|---|---|---|
| none | no harness process | **user**, attended or unattended |
| none | registered harness of agent X | agent X. Log "agent X called without its token" |
| none | a harness process with no record (agent started outside wisp) | agent of that kind; registered on the spot, task from its pane if it's in a wisp pane, else no task |
| valid, agent X | none (reparented, or started through tmux) | agent X |
| valid, agent X | registered harness of agent X | agent X |
| valid, agent X | registered harness of agent Y | agent Y. Log "token of X used under Y" |
| malformed, unknown, or of an ended agent | anything | agent: from the ancestry if it names one, else an agent with no task. Never the user |

An agent with no task gets the rules that apply today to an agent without a pane: it can read and add, and can't touch any task's whole-task actions or outcome line.

### How an agent gets its token

wisp issues the token to the **harness process**, never to a pane:

1. **Agents wisp starts** (restore, and any future "start an agent in this pane") run `wisp agent <kind> [--id <agent-id>] -- <harness args>` in the pane, typed in as today. `wisp agent` asks the daemon to register the agent (its own PID and start time; the daemon finds the pane from its ancestry and the task from the pane), gets back the token, sets `WISP_AGENT`, and calls `syscall.Exec` on the harness. `exec` keeps the PID and start time, so the record is already bound to the harness process. When the harness exits, the pane's shell, which never had the token, is back.
2. **Agents the user starts by hand** (typing `claude`): wisp's `SessionStart` hook calls `POST /v1/agents/register`. The daemon sees the hook's ancestry, finds the nearest harness process, and registers or finds its record. If the hook's environment has no `WISP_AGENT`, it appends `export WISP_AGENT=<token>` to `$CLAUDE_ENV_FILE`, so every later Bash command carries it. Hooks themselves don't get it; they're known by ancestry.
3. **omp started by hand** has no `CLAUDE_ENV_FILE`. It's an agent by ancestry, registered on first contact. Its tool calls carry no token, so a detached omp call is the one case that can look like the user (see weaknesses).

Users who want every hand-started agent to carry a token from the first moment can alias `claude` to `wisp agent claude --`. That's optional.

### Token format and the wire

- **Format:** `wa1.<agent-id>.<secret>`. `wa1` is the format version. `<agent-id>` is the agent record's ID (a ULID, 26 characters). `<secret>` is 16 random bytes, base64url, 22 characters. Example: `wa1.01JF3K8Q2V7X9M4N6P8R0T2W4Y.q3Zx9…`.
- **Storage:** the daemon stores `sha256(secret)` in the agent record and keeps an in-memory map from agent ID to hash. Verification is one lookup and one constant-time compare. There is no signing key on disk for an agent to read.
- **Environment variable:** `WISP_AGENT`. The name avoids `TOKEN`, `SECRET`, `KEY` and `PASSWORD`, so Claude Code's scrub doesn't remove it by name.
- **Headers on every request:** `Wisp-Agent: <token>` when `WISP_AGENT` is set; `Wisp-Tmux-Pane: %<n>` from `$TMUX_PANE` when it's set; `Wisp-Client: cli | hook | picker | status-line` as before. The client copies them from its environment and adds nothing else about identity.
- **Reply header:** `Wisp-Actor: agent; id=<agent-id>; kind=claude; task=<task>` or `Wisp-Actor: user; attended`, so `wisp --debug` and tests can see the decision. It never contains the secret.
- **Logging:** the daemon logs the agent ID and the evidence used ("ancestry", "token", "both", "mismatch"), never the header's value. `Wisp-Agent` is redacted in any request dump.

### What tmux provides

tmux is the source of pane identity. The daemon uses it through the tmux socket wisp is configured with, never through a client's `$TMUX`:

- **A pane table.** The daemon keeps, in memory, every pane's tmux ID, first process (`#{pane_pid}`), terminal (`#{pane_tty}`) and wisp pane ID (`#{@ws_pane}`). It loads the table with one `list-panes -a -F` at start and updates it from the tmux hooks wisp already installs (`after-new-window`, `after-split-window`, `after-kill-pane`, `pane-exited`, which call `wisp pane register` today, `command/status.go:619`).
- **The caller's pane.** Walking the caller's ancestry, the first PID that is some pane's `#{pane_pid}` names the pane. That covers the user's commands, the harness and its tool calls and hooks, because all of them run under the pane's first process. Only a caller that left the tree (reparented, or started by `tmux run-shell`) falls back to the `Wisp-Tmux-Pane` hint, and then only to pick a pane for an agent whose task is already known from its token.
- **Attended.** The caller's controlling terminal (`Tdev`) is a pane's `#{pane_tty}`, and the caller's process group is that terminal's foreground group (`Tpgid`). A command the user types passes. Agent tool calls don't: they have no controlling terminal.
- **Per-pane environment, for locators only.** `new-window -e`, `split-window -e`, `new-session -e` and `respawn-pane -e` set a variable for one pane. wisp can use them for non-secret values. It must not use them for `WISP_AGENT`, because the pane's first process is the user's shell (pitfall 1). Starting the harness as the pane's own command with `-e WISP_AGENT=…` would work only if the pane closes when the harness exits; a `claude …; exec $SHELL` command would hand the token to the shell that follows. `wisp agent` avoids both.
- **Panes never inherit an agent's environment.** All tmux commands that create sessions or panes run in the daemon, whose environment is clean, and they strip `WISP_AGENT`, `CLAUDECODE` and `CLAUDE_*` from anything passed through. That extends today's `withoutAgent` and `KeepAgentOut` to the new variable.
- **What tmux can't tell.** A command sent through the tmux server (`run-shell`, `new-window 'cmd'`, `send-keys`) runs under the server or the user's shell. tmux records which *client* sent it, but the client is just a `tmux` process the agent ran, and the daemon never sees it. This gap stays (weaknesses below).

### Hooks and the spool

Hook requests are resolved like any other: their ancestry reaches the harness. When the daemon is down, hooks spool (companion note). A spooled envelope has no peer, so the daemon can't check its sender. That's acceptable because hook events only change status, title and notifications; they can't perform any action the agent rules guard. The envelope keeps `Pane` and gains `Session` (from the payload) and `Agent` (the agent ID part of `WISP_AGENT`, never the secret), which the daemon uses only to attribute the event.

### Restore after a reboot

Agent records persist in SQLite: ID, kind, task, pane, harness session ID, and the secret's hash. After a reboot every bound process is gone, so each record is marked stopped and its token stops naming a live agent. Restore types `wisp agent claude --id <agent-id> -- --resume <session>` into the pane. The daemon binds the record to the new process and issues a new secret. The agent ID stays, so history and events stay attributed. Old tokens copied into transcripts no longer match, and per the decision table they still make the caller an agent.

### Weaknesses, and what covers each

| Weakness | Cover | What's left |
|---|---|---|
| The agent unsets `WISP_AGENT` | Ancestry: a synchronous call is still under the harness | Unset *and* detached (`(env -u WISP_AGENT wisp archive x &)` after the shell exits, `launchctl submit`, `at`) looks like the user. That's deliberate evasion, outside the threat model |
| The agent asks tmux to run the command (`tmux run-shell`, `new-window`, `send-keys`) | None in the daemon. Users can deny `Bash(tmux:*)` in Claude Code's permission rules, or allow only the read-only `tmux` subcommands an agent needs | Looks like the user |
| Token copied into transcripts or logs | Tokens only restrict; ancestry beats a token when both exist; the daemon never logs secrets; restore rotates secrets | An agent that reads another agent's token *and* detaches can act as that agent: set its outcome line, remove its worktrees |
| Harness scrubs the variable | Name chosen to avoid the scrub's name rules; ancestry still applies; `wisp doctor` checks that a tool call sees `WISP_AGENT` | A scrubbed *and* detached call looks like the user |
| Agent started outside wisp | `SessionStart` registration (Claude Code); harness match by `argv[0]` (Claude Code, omp, configurable like `restore.allow`) | An unknown harness, detached, looks like the user |
| Daemon autostarted by an agent's hook | `ctl.Spawn` gives the daemon a clean environment: drops `WISP_AGENT`, `CLAUDECODE`, `CLAUDE_*`, `TMUX`, `TMUX_PANE` | — |
| PID reuse | PID plus start time everywhere | — |
| A user command without a terminal (tmux binding, cron) | Classified *unattended user*; allowed by default | If a destructive action should need *attended*, that's a policy choice (open question) |

### Packages and signatures

```go
// package wire: additions to the daemon's wire format.
package wire

const (
	HeaderAgent    = "Wisp-Agent"     // wa1.<agent-id>.<secret>; never logged
	HeaderTmuxPane = "Wisp-Tmux-Pane" // $TMUX_PANE; a hint, used only off the pane's tree
	HeaderActor    = "Wisp-Actor"     // reply: the daemon's decision, no secrets

	EnvAgent = "WISP_AGENT"

	TokenPrefix = "wa1"
)

type ActorKind string

const (
	ActorUser  ActorKind = "user"
	ActorAgent ActorKind = "agent"
)

// Actor is the daemon's answer to "who is calling". Clients never send it.
type Actor struct {
	Kind      ActorKind
	Attended  bool   // user only: typed in a pane's terminal, in the foreground
	AgentID   string // agent only; "" for an agent with no record
	AgentKind string // claude | omp | …
	Task      string // the agent's own task; "" if none
	Pane      string // wisp pane id
	Evidence  string // ancestry | token | both | mismatch | none
}

// AgentToken is the parsed form of WISP_AGENT.
type AgentToken struct{ ID, Secret string }

func ParseAgentToken(s string) (AgentToken, error)
func (t AgentToken) String() string

// LaunchAgent is `wisp agent`: register the calling process, which is about
// to exec the harness. ID is set when restore reuses a record. The daemon
// finds the pane, and so the task, from the caller's ancestry.
type LaunchAgent struct {
	ID   string
	Kind string
	PID  int // the caller's own PID, checked against the peer credentials
}

// RegisterAgent is the SessionStart hook: bind the harness above the caller.
type RegisterAgent struct {
	Kind      string
	SessionID string
}

type AgentGrant struct {
	Actor Actor
	Token string // set only when the daemon issued a new secret
}
```

```go
// package daemon/ident: process evidence and the actor decision. Used only by
// daemon/server.
package ident

// Peer is the other end of a connection, read once in ConnContext.
type Peer struct {
	UID   int
	PID   int
	Start time.Time // from kern.proc.pid, to defeat PID reuse
}

func PeerOf(c net.Conn) (Peer, error)

// Process is what the kernel says about one process.
type Process struct {
	PID, PPID int
	Start     time.Time
	Argv0     string // from kern.procargs2; p_comm is unreliable for claude
	Exe       string
	TTY       int32 // controlling terminal device, -1 if none
	PGID      int32
	TPGID     int32 // the terminal's foreground process group
}

// Processes reads the process table. The darwin implementation uses
// sysctl; tests use a fake.
type Processes interface {
	Get(pid int) (Process, error)
	// Ancestry returns pid and its parents up to, not including, launchd.
	Ancestry(pid int) ([]Process, error)
}

// Harnesses recognises a harness process: claude, omp, or configured names.
type Harnesses interface {
	Match(p Process) (kind string, ok bool)
}

// Agents is the store of agent records.
type Agents interface {
	ByToken(t wire.AgentToken) (Record, bool)
	ByProcess(pid int, start time.Time) (Record, bool)
	Launch(ctx context.Context, req wire.LaunchAgent, harness Process) (Record, string, error)
	Register(ctx context.Context, req wire.RegisterAgent, harness Process) (Record, string, error)
	MarkStopped(ctx context.Context, id string) error
}

type Record struct {
	ID, Kind, Task, Pane, SessionID string
	PID                             int
	Start                           time.Time
	SecretHash                      [32]byte
	Running                         bool
}

// Pane is one row of the daemon's pane table, read from tmux.
type Pane struct {
	TmuxID   string // %12
	WispID   string // @ws_pane
	FirstPID int    // #{pane_pid}
	TTY      int32  // device of #{pane_tty}
}

// Panes is the pane table. The tmux implementation loads it with
// list-panes -a and updates it from wisp's tmux hooks.
type Panes interface {
	ByFirstPID(pid int) (Pane, bool)
	ByTTY(dev int32) (Pane, bool)
	ByTmuxID(id string) (Pane, bool)
}

type Resolver struct {
	Procs     Processes
	Harnesses Harnesses
	Agents    Agents
	Panes     Panes
	Logf      func(format string, args ...any)
}

// Resolve applies the decision table. It never returns ActorUser when a
// token was sent or a harness is in the ancestry.
func (r *Resolver) Resolve(ctx context.Context, p Peer, h http.Header) (wire.Actor, error)
```

```go
// package command

// RunAgent is `wisp agent <kind> [--id <agent-id>] -- <harness args>`:
// register this process with the daemon, set WISP_AGENT, and exec the
// harness. It refuses when the caller is already an agent.
func RunAgent(args []string)

// RunWhoami is `wisp whoami`: print the daemon's Actor for this process,
// with the evidence used. For debugging and `wisp doctor`.
func RunWhoami(args []string)
```

### Changes to the daemon note's design

- `wire.Caller.Actor` is removed; the server puts a `wire.Actor` in the request context from `ConnContext`, as tailscale stores its actor.
- `wire.Caller.TmuxPane` becomes the `Wisp-Tmux-Pane` header, and the daemon checks it against the ancestry instead of trusting it.
- `wire.HookEnvelope` gains `Session` and `Agent` (agent ID only).
- `ctl.Spawn` starts the daemon with a scrubbed environment.
- New endpoints: `POST /v1/agents/launch`, `POST /v1/agents/register`, `GET /v1/whoami`. An agent caller gets `403` on both registration endpoints unless it is registering the harness that is its own ancestor (the `SessionStart` case).
- The agent rules move from `refuseAgent` in each command to the daemon's handlers, which check `Actor` before acting. The CLI keeps a local check only to print the refusal early.

## Open questions

- **Should the most destructive actions need an attended user?** Removing a whole task with `--force` could require the caller to be in a pane's foreground, which no agent tool call is today. It would also refuse tmux key bindings and scripts that do it. Start with "user" and revisit if an agent ever gets through the tmux gap.
- **Does Claude Code's scrub match `WISP_AGENT` by value?** The docs say it looks at "the shape of its value". A 22-character base64url secret after a `wa1.` prefix may or may not match. `wisp doctor` should check from a tool call, and ancestry covers it meanwhile.
- **Is `wisp agent` worth it now?** The `SessionStart` path gives Claude Code agents a token without it. `wisp agent` adds omp tokens, a token from the agent's first moment, and record reuse on restore. Restore needs it most.
- **Should an agent be able to start another agent in its own task?** That needs `POST /v1/agents/launch` from an agent caller, bound to its task. Refused in the first version.
- **Linux.** The same design works with `SO_PEERCRED` (or `SO_PEERPIDFD`) and `/proc`, where every ancestor's environment is readable. Not needed for wisp now.
