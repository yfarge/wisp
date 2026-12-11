# How other tools restore sessions and agent conversations

Researched 2026-12-05 for the ws next map. The question: after a reboot or a dead tmux server, how do other products bring back a workspace, and in particular how do they map a terminal pane back to the exact coding-agent conversation that was running in it?

Sources are each project's docs and source code, shallow-cloned on 2026-12-05 (commits listed under [Sources](#sources)), the Rex docs bundle (`llms-full.txt`), and the official Claude Code docs at code.claude.com. Claude Code facts were also checked on this machine (Claude Code 2.1.337, tmux 3.8) with read-only commands: `claude --help`, `claude agents --json`, `tmux list-panes -a`, `ps`, and directory listings under `~/.claude`. Nothing interactive was started and no setting was changed. Claims that come from reading code rather than docs say so. Anything inferred or not checked is marked **unverified**.

## Summary

Every tool that gets the *right* conversation back does the same thing: it records the agent's session ID per pane while the agent runs, and on restore runs `claude --resume <id>` in that pane. The tools differ only in where the ID comes from and how the pane is identified.

- **The ID comes from the agent, never from guessing.** Rex, Orca, agent-deck, agent-of-empires and tmux-claude-continuity all take it from a Claude Code hook payload (`session_id`). agent-deck and T3 Code also mint the ID up front (`--session-id <uuid>`, or the Agent SDK's `sessionId`). agent-of-empires states the rule outright: it "never scans a shared store or infers an identity from recency".
- **The pane is identified by an environment variable that the hook inherits.** Orca uses `ORCA_PANE_KEY`, agent-deck `AGENTDECK_INSTANCE_ID`, zellij `ZELLIJ_PANE_ID`, Rex a per-terminal token, and workmux and tmux-claude-continuity use tmux's own `TMUX_PANE`. Claude Code documents that hook processes inherit its environment.
- **Tools that use recency get it wrong in exactly ws's case.** `workmux resurrect` keeps one recovery candidate per working directory and relaunches with `--continue`, so six Claude windows in one worktree come back as one, in the most recent conversation. claude-squad and tmux-resurrect on their own restart Claude fresh.
- **Non-agent processes** come back as a shell in the last directory (Rex, Orca, tmux-resurrect by default). Zellij re-runs the saved command behind a "Press ENTER to run" banner. tmux-resurrect re-runs only an allow-list. Only Rex and zellij let any program declare its own resume command.

For `ws`, the most reliable mapping is a Claude Code `SessionStart` hook, which fires on startup, resume, `/clear`, compaction and fork. The hook reads `session_id`, `transcript_path` and `cwd` from stdin, plus `$TMUX_PANE` and `$PPID`. It writes a per-pane record into the workspace. Alongside it, `ws` saves the session's window layout periodically, and reconciles the records against `claude agents --json`, which reports `pid`, `sessionId` and `cwd` for every running interactive Claude. On this machine all 24 interactive Claude processes joined to a tmux pane through the process tree. Restore then runs `claude --resume <id>` (with kept flags) in the recorded window and directory. See [the recommended mapping](#the-most-reliable-pane-to-conversation-mapping-for-ws).

## Comparison

| Tool | What's saved | Where | Trigger | How the agent conversation is matched | What happens to other processes |
|---|---|---|---|---|---|
| **Rex** (Superlogical) | Sessions, tabs, panes, labels, each pane's cwd, and a "program resume record" per pane | `servers/<id>/snapshot` under the state directory: `~/Library/Application Support/rex` on macOS, `~/.local/state/rex` on Linux. Files are `0600`, and saved commands are plain text | Automatic on server restart. Clients reattach to the live server, so a client restart loses nothing | The program reports its own resume command over OSC 7577 (the Program Resume Protocol). For Claude Code, Rex's hook reports `claude --resume <uuid>` plus flags. Rex keeps the report only if a trust rule (`resume.trust.claude.*`) matches the command, flags and directory | The shell restarts in the last cwd, unless the program reported a resume command or matches a `detect` rule. Rex never tries the same saved program twice |
| **workmux** | One JSON file per agent pane: `workdir`, `pane_pid`, `command`, `boot_id` (tmux start time), `agent_kind`, `agent_session_id`, window and session names | `~/.local/state/workmux/agents/{backend}__{instance}__{pane_id}.json` | Manual: `workmux resurrect [--dry-run]`, run per repo | Matches the state file's cwd to a worktree, keeping **one candidate per exact cwd**, then opens the worktree with `ResumeMode::Continue`, which appends `--continue`. It stores `agent_session_id` but resurrect doesn't use it (code) | Reopens the worktree's configured windows through `workflow::open`. Windows you added aren't recorded (inferred from code). Skips the main worktree and worktrees already open |
| **Orca** | Open worktrees, tabs, splits, focused tab, scrollback, and per-pane agent identity | App state, plus a background daemon that owns the PTYs. Agent identity goes in a SQLite identity database fed by hooks (`src/main/agent-hooks/identity/`) | Every launch | Hooks carry `ORCA_PANE_KEY`, `ORCA_TAB_ID` and `ORCA_WORKTREE_ID` from the pane's environment. Resume runs `claude [--effort X] --resume <session_id>` in the recorded cwd (`agent-resume-argv.ts`) | **On app quit**, agents keep running in the daemon and Orca warm-reattaches. **On reboot**, the docs say agents are gone and only the layout and last scrollback return, so you re-run the agent. Newer code (e923d064) also has "restart offers" for terminal workers lost to a reboot, and a "Resume working chats automatically after a restart" setting (**unverified** how this applies to plain terminal tabs). Hibernation and Session History resume with the same `--resume <id>` |
| **agent-deck** | Instance JSON with `ClaudeSessionID`, the authoritative copy. It's mirrored into the tmux environment (`CLAUDE_SESSION_ID`) and a hook sidecar | Instance storage, `~/.agent-deck/hooks/<instance>.sid`, and `~/.agent-deck/logs/session-id-lifecycle.jsonl` | Per instance: `agent-deck session start` or `restart`, or `r` in the TUI. No bulk restore was found (**unverified**) | It mints the UUID before launch. The start command is `claude --resume <id>` if the transcript exists, else `claude --session-id <id>`. It rebinds the ID only on tmux-env or hook evidence, as with `/clear`. Disk scans are "non-authoritative" | One agent per tmux session, so there are no extra windows to restore. On Linux it wraps tmux in `systemd-run --user --scope` so an SSH logout doesn't kill it |
| **agent-of-empires** | A per-session recorded conversation identity, with a durable failure marker | AoE's own store, written through its daemon | Restart of an AoE session (`auto_resume_on_restart`) | A "pane-scoped native hook" for Claude Code. It never infers from recency. `/clear`, fork and continue rotate the identity when the agent publishes it. `aoe session set-session-id` pins an ID. A failed resume probe (about 2 seconds) is recorded, and the next restart starts fresh | One agent per session |
| **claude-squad** | Instance list: title, path, branch, program | `~/.claude-squad/state.json` | On load, a missing tmux session makes the instance `Paused`. Press `r` to resume | **None.** Resume runs `tmux new-session … <program>`, which starts Claude fresh with no `--resume` (`session/instance.go`, `session/tmux/tmux.go`) | One program per instance |
| **T3 Code** | Threads, messages and provider session runtime (`resumeCursor`) | SQLite at `<baseDir>/userdata/statev2.sqlite`, with `baseDir` defaulting to `~/.t3` | The server reopens a thread on the next turn | Not a terminal. It drives Claude through the Agent SDK: a new thread passes `sessionId: <nativeThreadId>` and later turns pass `resume: <nativeThreadId>` (`ClaudeAdapterV2.ts`). If Claude can't find the transcript, it offers to continue in a new Claude session seeded with the thread's history | n/a, since there are no panes |
| **tmux-resurrect** (+ continuum) | Per pane: session, window index, pane index, title, cwd, current command, and full command line (from `ps`/`pgrep`). Optionally pane contents | `~/.tmux/resurrect/` if it exists, else `~/.local/share/tmux/resurrect/`. Timestamped text files with a `last` symlink | Manual `prefix C-s` / `C-r`. Continuum saves every 15 minutes and auto-restores **only when the tmux server starts** | None by itself. `@resurrect-processes` re-runs listed commands, optionally rewriting them (`"~claude->claude *"`). A strategy script gets only `(command, cwd)`, not the pane, so it can't tell six Claudes in one directory apart | Only an allow-list (`vi vim nvim emacs man less more tail top htop …`) is re-run. Everything else gets a shell in the saved cwd |
| **tmux-claude-continuity** (community plugin on top of resurrect) | Claude session UUID per pane, plus the custom title | `~/.config/tmux-claude/panes/<session>-<window>-<pane>.session-id`, and `by-pid/<claude pid>.session-id` | A tmux-resurrect post-restore hook | `SessionStart` and `Stop` hooks write `session_id`, keyed by `$TMUX_PANE` (resolved to session-window-pane) and `$PPID`. After restore it sends `claude --resume <uuid>` to each pane that ran Claude | Same as tmux-resurrect |
| **zellij** | Layout (tabs and panes) and each pane's command. Optionally viewport and scrollback | Layout files in the system cache directory, saved every 60 seconds (`serialization_interval`) | `zellij attach` to a dead session | A program declares its resume command with `zellij action set-resurrect-command -- <cmd>` for `$ZELLIJ_PANE_ID` (or `--pane-id`), with `--cwd` | Commands wait behind a "Press ENTER to run…" banner unless you pass `--force-run-commands` |

## How each one works

### Rex

- **What restores** ([Session Restore](https://www.superlogical.com/rex/docs/features/session-restore)): restarting a client restores everything, because the server holds the state. Restarting the server "restores all your sessions, tabs, and panes with their labels". Programs come back in one of three ways: the program supports the Program Resume Protocol, a `detect` rule matches it, or Rex restarts the shell in the last cwd.
- **Claude Code**: "comes back in the same pane, in the same conversation, with the flags the rule keeps, such as `--model opus`". It needs three things: the hook that `rex skill setup` installs in `~/.claude/settings.json`, a trust rule (Rex ships one), and a supported shell. The resumed Claude "starts with the environment of a new terminal", so variables exported by hand are gone.
- **Debug record** (`rex block call -b "$REX_BLOCK" program_resume_records`): the docs show `{"owner":{"pid":96556,"name":"2.1.332"},"program":"claude","cwd":…,"chosen":true,"trusted":true,"rule":"claude","command":["claude","--resume","4394937c-…","--model","opus"]}`. The owner `name` is Claude's process name, its version string.
- **The protocol** ([Program Resume Protocol, OSC 7577](https://www.superlogical.com/rex/docs/build/program-resume)): a report is `OSC 7577 ; pid=…:time=…:argv=<base64,…>[:cwd=<base64>]:mac=<sha256> ST`. The `mac` hashes the body together with a token the terminal hands out in `OSC7577_TOKEN`. Clear the record with `clear=1`. `pid` names the owning process, and "a helper such as a wrapper script or a hook can send a report on behalf of another program by using that program's pid". The terminal clears a record when its pid exits, but "SHOULD treat an owning process that exited shortly before the terminal ended as still running", and should store the process start time to catch pid reuse. Environment variables can't be sent.
- **How the Claude hook reports**: the docs say only "Rex's hook reports the session". Which hook event it uses, and how it writes the escape sequence to the pane's terminal, aren't documented. The owner pid being Claude's (name `2.1.332`) fits a hook reporting on Claude's behalf. **Unverified.**
- **Resume rules** ([Resume Rules](https://www.superlogical.com/rex/docs/customize/resume-rules)): the built-in `claude` rule is `claude --resume <uuid>`, with "44 kept, 12 dropped" flags. It keeps the flags that shape a session (`--model`, `--permission-mode`, `--dangerously-skip-permissions`) and drops the ones that pick a session or start a task (`--continue`). Example: started as `claude --dangerously-skip-permissions --model opus -c "fix the tests"`, resumed as `claude --resume 015d3962-... --dangerously-skip-permissions --model opus`.
  - Settings: `resume.trust.claude.dir` limits resume to directories. `resume.trust.claude.flags.<flag>` can be `false`, which stops trusting the flag, or `"drop"`, which resumes without it. `resume.defaults = false` turns off every built-in rule.
  - A process "under a program other than a shell, such as a sandbox" isn't trusted. Neither is `claude -p`, nor a launch with an unlisted flag.
- **Not resumed when** the directory is gone, the rules don't trust the command, `init.lua` failed to load, Rex already tried once, or the user quit the program ("Its record goes away about 2 seconds after it exits").

### workmux

- **Docs** (`docs/src/content/docs/reference/commands/resurrect.md`): it "Reads agent state files from `~/.local/state/workmux/agents/`", "Matches each state file's working directory to a git worktree in the current repo", skips worktrees that are already open, gone, or the main worktree, and "Opens each matched worktree with the resume arguments for the remembered agent". History from earlier boots "is compacted to one recovery candidate per exact working directory".
- **Code**: `src/command/resurrect.rs` opens with `resume_mode: ResumeMode::Continue`. `src/multiplexer/mod.rs` turns that into `profile.continue_flag()`, which is `--continue` for Claude. `ResumeMode::ForkSession(id)`, the only path that passes an ID, is used for forks, not resurrect. `AgentState.agent_session_id` exists, and `set_window_status.rs` fills it from the hook payload's `session_id`, but it isn't used to pick the conversation on resurrect.
- **Pane identity**: the state file is keyed by `{backend}__{instance}__{pane_id}`. Hooks find the pane from `TMUX_PANE` (`src/main.rs`) or from process ancestry. `boot_id`, the tmux server start time, tells a crash apart from a pane you closed on purpose.

### Orca

- **Docs** (`docs/site/content/docs/model/session-restore.mdx`): "A background daemon owns the PTYs, so closing the app window doesn't kill Claude Code". "The daemon dies when the host does, so anything that takes the whole machine down — reboot, OS update, kernel panic, hard power-off — ends every running agent. On next launch the worktrees, tabs, splits, and last-known scrollback come back, but the agent processes themselves are gone. Re-run the agent in any tab to keep going."
- **Resume command** (`src/shared/agent-launch/startup/agent-resume-argv.ts`): for Claude, `['claude', ...(effort ? ['--effort', effort] : []), '--resume', id]`, when `providerSession.key === 'session_id'`. The metadata type records `cwd` ("resume runs there, not the pane's start folder (#16960)"), `transcriptPath`, `effort` and `permissionMode`. One code comment claims "recent Claude filenames differ from session_id". That disagrees with the Claude docs and with what this machine shows (see below). **Unverified.**
- **Pane identity**: hook scripts read `$ORCA_PANE_KEY`, `$ORCA_TAB_ID`, `$ORCA_AGENT_LAUNCH_TOKEN` and `$ORCA_WORKTREE_ID` from the environment (`src/main/agent-hooks/installation/scripts/hook-post-command.ts`).
- **Hibernation** (`agents/hibernation.mdx`): Orca stops idle finished agents, and when you return to the tab it "relaunches the agent CLI with the same resume flags … `claude --resume <id>`". "If the agent CLI can't resume the session for any reason (the transcript was deleted, the provider rotated the session ID), the terminal opens to a fresh prompt."

### agent-deck

- **ID lifecycle** (`docs/session-id-lifecycle.md`):
  - IDs are bound only from the tmux environment (`*_SESSION_ID`), the hook payload's `session_id`, or the hook sidecar. "Disk scans are non-authoritative for identity binding." "Tool-driven ID rotation (`/clear` or equivalent) is accepted only when surfaced by tmux/hook evidence."
  - `Start()`, `StartWithMessage()` and `Restart()` "route through `buildClaudeResumeCommand()` whenever `ClaudeSessionID != ""`". That builds `claude --resume <id>` "when JSONL evidence exists and `claude --session-id <id>` otherwise".
  - The code comment explains: "use --session-id instead of --resume to avoid 'No conversation found' error" (`internal/session/instance_cmd_build.go`).
- **Why** (`docs/SESSION-PERSISTENCE-SPEC.md`): on 2026-04-14 an SSH logout killed the tmux server, and "all live Claude conversations were lost". The fix runs tmux under `systemd-run --user --scope` by default on Linux and makes resume work from any state (`stopped`, `error`, cold boot). For custom wrapper commands, its REQ-7 falls back to the newest JSONL in `~/.claude/projects/<cwd-encoded>/`. That's a recency heuristic used only when no ID was ever captured.

### agent-of-empires

- **Docs** (`docs/guides/session-resume.md`): Claude Code's ID is captured by a "Pane-scoped native hook". "AoE never scans a shared store or infers an identity from recency." "Runtime conversation changes such as `/clear`, `/new`, fork, continue, or a fresh pane generation rotate the recorded identity when the native agent publishes the change."
- **Failure handling**: a resume probe watches about 2 seconds. On failure it "preserves the ID, records a durable failure marker", and the next restart starts fresh instead of looping. `aoe session set-session-id <session> <id>` pins a conversation. The docs also note that "`TERM`, `TMUX` and `TMUX_PANE` come from the new pane", so a restored process sees the new pane's identity, not the old one.

### claude-squad

`session/instance.go`: "If the tmux server died since we last ran (reboot, crash, `tmux kill-server`), the session is gone but the worktree and branch are still on disk. Park the instance as Paused so Resume can rebuild it." `Resume()` calls `tmuxSession.Start(path)`, which runs `tmux new-session -d -s <name> -c <dir> <program>`. No resume flag is added, so the conversation is lost.

### T3 Code

`apps/server/src/orchestration-v2/Adapters/ClaudeAdapterV2.ts`: `const threadIdentity = input.resume ? { resume: input.nativeThreadId } : { sessionId: input.nativeThreadId }`. T3 picks Claude's session ID itself for a new thread, then resumes by it. Threads and provider runtime rows live in `statev2.sqlite` (`apps/server/src/config.ts`, `persistence/ProviderSessionRuntime.ts`). When the transcript is gone, the adapter's message is "Claude Code could not find this conversation to resume. Send the message again to continue in a new Claude session with this thread's history."

### tmux-resurrect and tmux-continuum

- **Saved format** (`scripts/save.sh`): one tab-delimited `pane` line per pane, holding `session_name`, `window_index`, `window_active`, `window_flags`, `pane_index`, `pane_title`, `pane_current_path`, `pane_active`, `pane_current_command`, `pane_pid` and `history_size`. The full command line comes from a save strategy (`ps`, `pgrep`, `linux_procfs`, `gdb`). The save directory is `~/.tmux/resurrect` if present, else `${XDG_DATA_HOME:-~/.local/share}/tmux/resurrect` (`scripts/helpers.sh`), with `last` pointing at the newest file.
- **Program restore** (`docs/restoring_programs.md`): only "a conservative list of programs is restored by default". `@resurrect-processes` adds more. `~` matches a substring of the full command, `->` replaces the command, and ` *` keeps the saved arguments. `:all:` is called "dangerous!".
- **Strategies**: a strategy is `strategies/<cmd>_<name>.sh`, called with `(ORIGINAL_COMMAND, DIRECTORY)` (`scripts/process_restore_helpers.sh`, `strategies/nvim_session.sh`). It never sees the pane, so it can't choose between several Claude sessions in one directory.
  - A workaround follows from this: if Claude was **launched** with its ID in argv (`claude --session-id <uuid>` or `--resume <uuid>`), `"~claude->claude *"` replays that ID. But `/clear` changes the ID without changing argv, and replaying `--session-id` on an existing session may fail (agent-deck avoids exactly that). **Unverified.**
- **Hooks** (`docs/hooks.md`): `@resurrect-hook-post-save-layout`, `-post-save-all`, `-pre-restore-all` and `-pre-restore-pane-processes`.
- **Continuum** (`README.md`): saves every 15 minutes. "automatic restore happens **exclusively** on tmux server start".
- **Recipe for Claude: tmux-claude-continuity** ([MadAppGang/tmux-claude-continuity](https://github.com/MadAppGang/tmux-claude-continuity), `scripts/on_session_start.sh`):
  - A `SessionStart` hook reads `session_id` from stdin and resolves `$TMUX_PANE` to `#S-#I-#P`. It writes the UUID to `<session>-<window>-<pane>.session-id`, and to `by-pid/$PPID.session-id` because "$PPID is the Claude process that invoked this hook".
  - It skips subagents (`agent_type` set) and `-p` runs by checking the argv of `$PPID`.
  - It writes nothing when `TMUX_PANE` is empty, because `tmux display-message -t ""` resolves to "the active pane of the current client" and once overwrote another pane's record.
  - It notes that the position key "drifts when tmux windows are renumbered, moved, or swapped", which is why it also keeps the pid key.
  - Its `docs/empty-title-restore-bug.md` documents a tmux-resurrect bug: an empty `pane_title` shifts the columns, so non-first panes restore in `$HOME` and `claude --resume` runs from the wrong directory.

### zellij

[Session resurrection](https://zellij.dev/documentation/session-resurrection.html): zellij "serializes the session layout (panes and tabs) and the command running in each pane" to the cache directory every 60 seconds. Restored commands sit behind a "Press `ENTER` to run..." banner unless you pass `zellij attach --force-run-commands`. `zellij action set-resurrect-command -- opencode -s ses_abc123` lets a program override the detected command for its pane (`$ZELLIJ_PANE_ID` or `--pane-id`, plus `--cwd`). `post_command_discovery_hook` can rewrite detected commands.

## Claude Code facts that decide the design

| Question | Answer | Source |
|---|---|---|
| Does the `SessionStart` payload include the session ID, source and cwd? | Yes. The common fields are `session_id`, `transcript_path`, `cwd`, `permission_mode`, `hook_event_name` and others. `SessionStart` adds `source` (`startup`, `resume`, `clear`, `compact`, `fork`), plus `model` (sometimes omitted, for example after `/clear`), `agent_type` (with `--agent`) and `session_title` | [Hooks reference](https://code.claude.com/docs/en/hooks) |
| What does `source` mean? | `startup` is a new session. `resume` is `--resume`, `--continue` or `/resume`. `clear` is `/clear`. `compact` is auto or manual compaction. `fork` is `--fork-session`, `/fork`, `/branch`, or moving a conversation to the background | Hooks reference |
| What `cwd` does the hook get? | "Current working directory when the hook is invoked". It "is the worktree root after Claude enters a worktree, and the new directory after Claude runs `cd`". Hook handlers "run in the current directory with Claude Code's environment" | Hooks reference |
| Do hooks inherit `$TMUX_PANE`? | Yes. "A hook process inherits the parent environment, apart from the `OTEL_*` exporter variables … and, when `CLAUDE_CODE_SUBPROCESS_ENV_SCRUB` is set to `1`, the variables it strips." Locally, a Claude subprocess here sees `TMUX_PANE=%153` and `TMUX` set. workmux, tmux-claude-continuity and Orca's `ORCA_PANE_KEY` all depend on this | Hooks reference; local check; code cited above |
| Does `/clear` create a new session ID? | Yes, in effect. "`/clear`: start fresh with an empty context. Claude Code saves the previous session; resume it with `/resume`". `SessionStart` fires with `source: clear`, and `SessionEnd` has a `clear` reason. The docs never say "new ID" in so many words, but the previous session stays resumable on its own, and agent-deck and agent-of-empires both treat `/clear` as an ID rotation | [Sessions](https://code.claude.com/docs/en/sessions); Hooks reference |
| Does compaction change the ID? | Not documented. A resumed compacted session "continues with the last compaction's summary, the messages that compaction left unsummarized, and every message since", which reads as the same session and transcript. `SessionStart` fires with `source: compact` either way. **Unverified** | Sessions |
| How are sessions keyed on disk? | `~/.claude/projects/<project>/<session-id>.jsonl`, "where `<project>` is your working directory path with non-alphanumeric characters replaced by `-`". Names over 200 characters are truncated and hashed. Locally, all 24 live sessions have `<sessionId>.jsonl` under the encoded `cwd`, including the one whose cwd is `<repo>/.claude/worktrees/<name>` (directory `-Users-…-work-api--claude-worktrees-…`) | Sessions; local listing (names only) |
| What does `claude --resume <id>` do from a different cwd? | "You can run `claude --resume <session-id>` from any directory." It searches "the current project directory and its git worktrees", then "every other project on this machine" (cross-project since v2.1.223), and resolves only if exactly one other project holds it. Otherwise it prints `No conversation found with session ID: <id>`. It also accepts an absolute `.jsonl` path. When "the session's own worktree no longer exists, Claude Code resumes it in your current directory" | [CLI reference](https://code.claude.com/docs/en/cli-reference); Sessions |
| What does `--continue` do? | "Load the most recent conversation in the current directory". That's wrong whenever more than one Claude shares a directory | CLI reference |
| What survives a resume? | History, model, permission mode (from a terminal resume by ID), active goal and scheduled tasks. **Not** `--mcp-config`, `--plugin-dir`, `--add-dir`, `--settings`, `--fallback-model` or `--tools`/`--allowedTools`/`--disallowedTools`, which you must pass again. Background Bash and monitor tasks aren't restored | Sessions |
| What happens with two terminals on one ID? | "If you resume the same session in two terminals … both write to one transcript. When you resume that session later, messages from one of them can be missing." | Sessions |
| What does `claude agents --json` report? | "active sessions (interactive and background) as a JSON array". The fields observed locally are `id`, `kind` (`interactive`/`background`), `pid`, `sessionId`, `cwd`, `name`, `startedAt`, `status`/`state`. **No pane.** All 24 interactive entries had a `pid`, and every one joined to a tmux pane by walking `ppid` up to a `#{pane_pid}`. `pane_current_path` equalled the reported `cwd` for all 24. Whether `sessionId` updates after `/clear` in a running process is **unverified** | CLI reference; `claude agents --json` (2.1.337) |
| What is `~/.claude/sessions/<pid>.json`? | Documented only as "one small file per running session, used to detect concurrent sessions and crashes … removes each file when its session exits and clears crash leftovers on the next launch". Locally each file has `pid`, `sessionId`, `cwd`, `kind`, `procStart`, `status` and a **`tmux` field such as `"<session>:@12.%12"`** (session name, window ID, pane ID). That field isn't documented, and the format is internal | [.claude directory](https://code.claude.com/docs/en/claude-directory); local inspection of keys |
| Can the ID be chosen up front? | Yes: `--session-id <uuid>` ("must be a valid UUID"). Whether it errors when the UUID already has a transcript isn't documented. agent-deck's code uses `--resume` once a transcript exists. **Unverified** | `claude --help`; agent-deck |
| How long do transcripts last? | `projects/<project>/<session>.jsonl` is deleted once "older than `cleanupPeriodDays`" (default 30) | .claude directory |

## The most reliable pane-to-conversation mapping for ws

Today's numbers on this machine: 67 tmux panes and 24 interactive Claude processes across 14 tmux sessions. One session has 7 Claude panes, and the most Claude processes sharing a single cwd is 6. One Claude runs in a Claude worktree under `.claude/worktrees/`. So `--continue` and any cwd-keyed scheme are out. The mapping has to be per pane and carry an explicit session ID.

### 1. Capture: a `SessionStart` hook writes a per-pane record (primary)

Install one command hook for `SessionStart` with no matcher, so it fires for `startup`, `resume`, `clear`, `compact` and `fork`, for example `ws hook session-start`. It:

1. Reads stdin and takes `session_id`, `transcript_path`, `cwd`, `source` and `agent_type`.
2. Exits if `$TMUX_PANE` is empty. Never call `tmux display -t ""` (the tmux-claude-continuity lesson). Also exits if `agent_type` is set or if `$PPID`'s argv has `-p`, `--print` or `--output-format`. Those runs never own a pane.
3. Resolves the pane: `tmux display -p -t "$TMUX_PANE" '#{session_name}\t#{window_id}\t#{window_index}\t#{window_name}\t#{pane_index}\t#{pane_id}'`. If the session name isn't a `ws` workspace session, it exits.
4. Captures the launch argv of `$PPID`, the Claude process (`ps -o args= -p $PPID`), and its start time (`ps -o lstart=`) to guard against pid reuse, as Rex's spec recommends.
5. Writes the record atomically to the workspace's state, keyed by `pane_id`. It overwrites the previous record for that pane, which is how `/clear`, `/resume`, `/branch` and compaction are picked up.

This is documented behavior: hook payload fields and environment inheritance. It's event-driven, and it's what Rex, Orca, agent-deck, agent-of-empires and tmux-claude-continuity converge on.

Also consider a `CwdChanged` hook, or refresh `cwd` during reconcile. `SessionStart` doesn't fire again when Claude later enters a worktree, and the hook's `cwd` changes only on the next event.

### 2. Snapshot: save the window layout too, and reconcile against `claude agents --json`

`ws save <name>` records every window in the session: index, name, `pane_current_path`, layout and each pane's index. That brings back windows you added yourself. For each pane, it then decides what was running:

- **Claude**: join `claude agents --json` (documented, `kind == "interactive"`) to panes by walking `ppid` from the Claude `pid` up to `#{pane_pid}`. Take `sessionId` and `cwd` from there. If the hook record for that pane names the same pid, keep its extra fields (argv, transcript path). If the hook record is missing, because the Claude predates the hook, the agents output fills the gap. If they disagree, believe the hook when its `source` is newer, since agents may lag `/clear` (**unverified**).
- **A Claude that's gone** from the agents list is dropped from the snapshot, so a Claude you quit on purpose isn't revived. The snapshot is overwritten only while tmux is alive, so the last one before a crash keeps every pane.
- **Anything else**: record `pane_current_command` and the full argv for display. On restore, re-run only commands from an allow-list or from the configured `[[windows]]`. Otherwise open a shell in the saved cwd, as tmux-resurrect and Rex do.

When to save: on every hook event (cheap), plus a tmux `after-new-window`/`after-kill-pane` hook or a short timer, like continuum's 15 minutes. Snapshots must exist *before* the crash. `~/.claude/sessions/` is cleared of "crash leftovers on the next launch", and `claude agents` lists only live processes.

Don't use `SessionEnd` to delete records. A tmux server death or reboot may also end Claude with a `SessionEnd` (`reason: other`; **unverified**), and that would erase exactly the records you need. Let the next snapshot drop exited Claudes instead. This is the same rule as Rex's "treat an owner that exited shortly before the terminal ended as still running".

The undocumented `tmux` field in `~/.claude/sessions/<pid>.json` gives the pane directly with no process walk. It's a useful cross-check, but don't depend on it, since its format is internal.

### 3. Restore: `ws resume` rebuilds from the snapshot, then resumes each Claude by ID

1. Create the session and windows from the snapshot: saved windows, layout and cwd. Fall back to the configured `[[windows]]` when no snapshot exists.
2. For each Claude pane, run `claude --resume <sessionId>` plus the kept launch flags. Use a Rex-style filter: keep `--permission-mode`, `--model`, `--effort`, `--add-dir`, `--mcp-config` and `--settings`. Drop `--continue`, `-c`, `--resume`, `--session-id`, a prompt argument and `-p`.
   - Run it from the recorded `cwd` if that directory still exists, which covers `.claude/worktrees/<name>`. Otherwise run it from the worktree root. `--resume <id>` searches the repo's git worktrees and then every project, and resumes in the current directory if the session's worktree is gone.
   - If `transcript_path` no longer exists (swept after 30 days, or a session that never got a message), start `claude` fresh in that pane and report it. Passing the absolute `transcript_path` instead of the ID is also documented and skips the ID search.
3. Resume each ID once per restore. If two panes record the same ID, which `/resume` into the same conversation can cause, resume one and leave the other with a note, because two writers lose messages. Mark each record as attempted so a crash during restore doesn't loop: Rex "never tries twice", and agent-of-empires keeps a failure marker.

### Optional: mint the ID at launch

For the configured Claude window, `ws` can launch `claude --session-id $(uuidgen) --permission-mode=auto` and store the UUID before Claude writes anything, the way agent-deck and T3 Code do. That covers a Claude that crashes before its first hook writes. It doesn't replace the hook, because `/clear` and `/resume` change the ID without changing argv.

## Pitfalls

- **`/clear`** starts a new conversation, and the old one stays resumable separately. Anything that captures the ID only at launch (argv, `--session-id`, a tmux env variable set by the launcher) goes stale after the first `/clear`. Only the `SessionStart` hook with `source: clear` catches it. `/resume <other>` and `/branch` change the pane's conversation the same way (`source: resume` and `fork`).
- **Compaction** fires `SessionStart` with `source: compact`. The docs imply the ID doesn't change (**unverified**). Handle it with the same overwrite, and don't treat it as a new conversation.
- **Several Claudes in one directory** (up to 6 here): `claude --continue`, `workmux resurrect`, agent-deck's REQ-7 newest-JSONL fallback, and tmux-resurrect strategies all collapse them into one. Only per-pane IDs work.
- **The Claude worktree cwd**: transcripts are keyed by the *current* cwd's encoded path (verified locally for the `.claude/worktrees/` session). Resume by ID still finds them, because the search covers the repo's git worktrees and then every project. But the pane should reopen in that worktree if it exists, otherwise the Claude resumes in the `ws` worktree root and edits the wrong checkout. `SessionStart`'s `cwd` doesn't update when Claude enters a worktree mid-session, so refresh it from `claude agents --json` or a `CwdChanged` hook.
- **Stale IDs**:
  - Transcripts age out after `cleanupPeriodDays` (default 30).
  - A session with no messages may have no transcript yet. agent-deck switches to `--session-id` exactly to avoid "No conversation found".
  - A Claude that exits leaves its pane record behind unless the snapshot drops it.
  - Pids get reused, so store the process start time (`procStart`).
  - tmux pane and window IDs (`%N`, `@N`) don't survive a server restart. Persist window index and name plus pane index for restore, and use `%N` only to correlate live state.
  - Window renumbering between save and restore shifts positional keys (tmux-claude-continuity's note). Save the layout and the Claude mapping in one snapshot.
- **Hooks don't always run**: Claude Code "runs no hooks at all until you trust the folder it starts in" (Rex docs), so a new `ws` worktree path can miss hooks until it's trusted (**unverified** for worktrees of an already-trusted repo). `--bare` and `--safe-mode` skip user hooks, and `CLAUDE_CODE_SUBPROCESS_ENV_SCRUB=1` may strip variables from hooks. The `claude agents --json` reconcile covers these gaps.
- **Flags aren't restored by resume**: MCP config, plugin dirs, `--add-dir`, `--settings` and tool lists have to be passed again. Permission mode *is* restored on a terminal `--resume <id>`, though `bypassPermissions` comes back as the default mode.
- **Secrets in saved argv**: Rex warns that "A saved command can hold a secret" (a system prompt, for example). Keep the snapshot `0600`, or save only the allow-listed flags.
- **Environment**: a resumed Claude gets the new pane's environment, not the old one (Rex; agent-of-empires: "`TERM`, `TMUX` and `TMUX_PANE` come from the new pane"). Anything `ws` injected at launch must be injected again.
- **The tmux-resurrect column bug**: an empty `pane_title` shifts columns, so non-first panes restore in `$HOME` (tmux-claude-continuity `docs/empty-title-restore-bug.md`). If `ws` reuses resurrect's format, prefix every free-text field.
- **The empty-target trap**: `tmux display -t ""` resolves to the active client's pane. A hook run outside tmux would then write to whatever pane you're looking at.

## Sources

Shallow clones, taken 2026-12-05 and deleted afterwards:

- workmux, https://github.com/raine/workmux at 26da71d (2026-12-01): `docs/src/content/docs/reference/commands/resurrect.md`, `src/command/resurrect.rs`, `src/workflow/resurrect.rs`, `src/multiplexer/mod.rs`, `src/multiplexer/types.rs`, `src/state/types.rs`, `src/state/store.rs`, `src/command/set_window_status.rs`, `src/main.rs`
- Orca, https://github.com/stablyai/orca at e923d064 (2026-12-05): `docs/site/content/docs/model/session-restore.mdx`, `docs/site/content/docs/agents/hibernation.mdx`, `docs/site/content/docs/agents/session-history.mdx`, `src/shared/agent-launch/startup/agent-resume-argv.ts`, `src/shared/agent-session/lifecycle/agent-session-resume.ts`, `src/main/agent-hooks/installation/scripts/hook-post-command.ts`, `src/main/agent-hooks/identity/agent-identity-worker-entry.ts`, `src/renderer/src/components/native-chat-recovery/offers/native-chat-resume-on-restart-store.ts`
- agent-deck, https://github.com/asheshgoplani/agent-deck at 63c0a01 (2026-12-06 UTC): `docs/session-id-lifecycle.md`, `docs/SESSION-PERSISTENCE-SPEC.md`, `internal/session/instance_cmd_build.go`, `llms-full.txt`
- agent-of-empires, https://github.com/njbrake/agent-of-empires at 386edd5 (2026-12-06 UTC): `docs/guides/session-resume.md`
- claude-squad, https://github.com/smtg-ai/claude-squad at 070eb93 (2026-11-13): `session/instance.go`, `session/tmux/tmux.go`, `config/config.go`, `config/state.go`
- T3 Code, https://github.com/pingdotgg/t3code at 4b9f2a62 (2026-12-05): `apps/server/src/orchestration-v2/Adapters/ClaudeAdapterV2.ts`, `apps/server/src/persistence/ProviderSessionRuntime.ts`, `apps/server/src/config.ts`
- tmux-resurrect, https://github.com/tmux-plugins/tmux-resurrect at cff343c (2023-03-06): `docs/restoring_programs.md`, `docs/hooks.md`, `docs/save_dir.md`, `scripts/save.sh`, `scripts/helpers.sh`, `scripts/process_restore_helpers.sh`, `strategies/nvim_session.sh`
- tmux-continuum, https://github.com/tmux-plugins/tmux-continuum at 0698e8f (2024-01-20): `README.md`
- tmux-claude-continuity, https://github.com/MadAppGang/tmux-claude-continuity at 3dc7b5a (2026-10-06): `README.md`, `scripts/on_session_start.sh`, `docs/empty-title-restore-bug.md`

Docs:

- Rex: https://www.superlogical.com/rex/docs/llms-full.txt, fetched 2026-12-05. Sections "Session Restore", "Resume Rules", "Program Resume Protocol (OSC 7577)" and "Agents" (`rex skill setup`)
- Zellij: https://zellij.dev/documentation/session-resurrection.html
- Claude Code: https://code.claude.com/docs/en/hooks, https://code.claude.com/docs/en/cli-reference, https://code.claude.com/docs/en/sessions, https://code.claude.com/docs/en/claude-directory

Local, read-only, on 2026-12-05: `claude --version` (2.1.337), `claude --help`, `claude agents --help`, `claude agents --json` (field names, kinds, pid-to-pane join), `tmux list-panes -a -F '#{pane_id} #{pane_pid} … #{pane_current_path}'`, `ps -axo pid,ppid,comm`, directory names under `~/.claude/projects/`, and key names plus the `pid`/`sessionId`/`tmux`/`procStart` values of `~/.claude/sessions/*.json`. No transcript contents were read.

Related notes: [Claude Code and omp coverage](2026-12-05-claude-code-and-omp-coverage.md), [terminal worktree managers](2026-12-05-terminal-worktree-managers.md), [multi-agent tools and status](2026-12-05-multi-agent-tools-and-status.md).
