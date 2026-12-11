# Claude Code config when one session spans several repos

**Question.** If Claude Code starts in a parent folder that holds worktrees of `server`, `client` and `tools`, which parts of each repo's Claude config apply? What do `--add-dir` and symlinks change?

**Method.**
- Read the Claude Code docs (fetched 2026-12-06).
- Built two fake repos, `api` and `web`. Each has a `CLAUDE.md`, `src/CLAUDE.md`, `.claude/rules/`, a skill, a command, a subagent, an `env` entry, a permission rule and logging hooks for `SessionStart`, `UserPromptSubmit` and `PreToolUse`.
- Ran `claude -p` 2.1.337 (Sonnet) in each layout. Each run read one file in each repo and ran `printenv`.
- Read results from the session transcript's attachments (`instructions`, `nested_memory`, `dynamic_skill`, `skill_listing`) and from the hook log, not from the model's own account.

## Findings

### Two traps when testing

Both made the first runs look as though nothing loaded:
- A `claude` started from inside another Claude Code session inherits `CLAUDE_CODE_CHILD_SESSION=1` and `CLAUDE_CODE_STARTER_READS_FOLDER_SETTINGS=0`, and loads no project config. The runs below unset them.
- Under `/private/tmp`, project `CLAUDE.md` files didn't load even inside a git repo, though settings, hooks and skills did. The runs below use `~/worktrees/_mrtest`.

### Verified results

| What, from each repo | Parent folder of real worktrees (A) | Parent folder of symlinks (D) | Start in `api`, `--add-dir web` (C) |
|---|---|---|---|
| `CLAUDE.md`, nested `src/CLAUDE.md`, `.claude/rules/*.md` | **Yes, on demand**: loaded once Claude read a file in that repo | **No.** Only the parent's own `CLAUDE.md` loaded | `api`: yes. `web`: no (docs: needs `CLAUDE_CODE_ADDITIONAL_DIRECTORIES_CLAUDE_MD=1`) |
| Skills in `.claude/skills/` | **Yes, on demand** (`dynamic_skill`) | **Yes, on demand** | Both, at startup |
| Commands in `.claude/commands/` | No | No | Both, at startup |
| Subagents in `.claude/agents/` | No | No | Both, at startup |
| Hooks in `.claude/settings.json` | **No.** None fired | **No** | `api`'s only. They fired for the read in `web` too |
| `env` in `.claude/settings.json` | No | No | `api`'s only |
| `$CLAUDE_PROJECT_DIR` and the hook's `cwd` | (no hooks ran) | (no hooks ran) | `api` |

The docs give the rule behind the table:
- `CLAUDE.md`, rules and skills in subfolders below the start folder load on demand.
- Settings, hooks, `env`, permissions and `.mcp.json` load only from the start folder's `.claude/`: "Hooks and other `.claude/settings.json` keys load from the current working directory's `.claude/` folder with no parent-directory fallback" ([permissions](https://code.claude.com/docs/en/permissions)).
- Subagents and output styles are found by walking up from the start folder, never down ([sub-agents](https://code.claude.com/docs/en/sub-agents)).
- `--add-dir` brings in skills, commands, subagents and only the `enabledPlugins` and `extraKnownMarketplaces` keys of settings. `permissions.additionalDirectories` grants file access only.
- `/cd <dir>` mid-session "loads the new directory's … project settings, hooks, MCP servers, skills, subagents, plugins its settings enable" and keeps the conversation. That's documented, but these tests didn't run it.
- `$CLAUDE_PROJECT_DIR` is "the project root where the session started" and doesn't change on `/cd` ([hooks](https://code.claude.com/docs/en/hooks)).

**Why symlinks lose `CLAUDE.md` (inferred).** Reading `api/src/file.txt` through a symlink resolves to the real path. The real path is outside the start folder, so on-demand `CLAUDE.md` loading never sees it. Skills still loaded.

### What this means for three work repos

None of the three repos has `.mcp.json`, `.claude/commands/` or `.claude/agents/`, so a parent folder loses only **hooks and permission rules**. Everything else arrives on demand: the long `CLAUDE.md` files, server's nested `CLAUDE.md` files, the tools repo's `rules/`, and dozens of skills in two repos.

| Repo | Hooks lost at a parent folder | Permission rules lost |
|---|---|---|
| server | `PreToolUse` Bash guards. `PreToolUse` Write/Edit style checks for TypeScript. A ticket reminder. A `SessionStart` script that only runs on the web | a few `Bash(pnpm …)` rules |
| client | One `PostToolUse` Edit/Write style check | none |
| tools | A `UserPromptSubmit` check. `PreToolUse` Edit/Write and Bash checks. Two `PostToolUse` hooks (a linter and a PR review) | a few rules for its SQL tooling |

Hook scripts and where they look:
- All are invoked through `$CLAUDE_PROJECT_DIR/.claude/hooks/…`, so copying them as written into a parent's settings would point at the parent.
- server's TypeScript hooks find their rule files with `import.meta.dirname`, so they don't depend on the start folder.
- One of the tools repo's hooks runs `cd "$CLAUDE_PROJECT_DIR"`. Another uses `git rev-parse` in the current directory.

## Options for a parent folder in `ws`

1. **A parent folder of real worktrees, plus a generated `.claude/settings.json`.** `ws` merges each repo's hooks and permission rules into the parent's settings:
   - It rewrites `$CLAUDE_PROJECT_DIR` to that repo's worktree.
   - It wraps each hook so it fires only when the tool call's `file_path` or `cwd` is inside that repo.

   On-demand loading covers the rest. This is the only option that gives one Claude every repo's guardrails. *Untested:* the wrapper, and scoping Bash hooks by the hook input's `cwd`.
2. **Start in the main repo with `--add-dir` for the others,** plus `CLAUDE_CODE_ADDITIONAL_DIRECTORIES_CLAUDE_MD=1`:
   - The main repo's config loads in full, and its hooks fire on the other repos' files too.
   - The other repos' skills, commands and subagents load at startup.
   - The other repos' hooks and permission rules don't load.
3. **A parent folder, with `/cd server` when the work moves into one repo.** That repo's full config loads, one repo at a time. Documented, but untested here.
4. **A parent folder of symlinks** (agent-deck's no-branch mode). Rule it out: the repos' `CLAUDE.md` files never load.

## How Orca, T3 Code and agent-deck handle it

Read from source on 2026-12-06: Orca `3714b2cb`, T3 Code `cd8743eb`, agent-deck `68dd4f6`. **None of the three reads a member repo's `.claude/settings.json`, so none of them carries per-repo hooks or permission rules into the task folder.**

- **Orca.** Each member repo becomes a real worktree inside the task folder. Loose files in the project's parent folder, such as `AGENTS.md` and `docker-compose.yml`, are symlinked into it. Agents open at the task root. MCP servers, environment variables and secrets are set in Orca's own project settings and injected into every terminal and agent. "Hook trust" in its docs means Orca's own setup hooks, not Claude Code's ([`multi-repo-projects.mdx`](https://github.com/stablyai/orca/blob/3714b2cb/docs/site/content/docs/model/multi-repo-projects.mdx)). Orca's source has no code that reads a member's `.claude/settings.json`.
- **T3 Code.** The thread folder mirrors the project folder. Tracked repos become worktrees, and every other entry is symlinked to the original. In `linkFolder` ([`TaskFolders.ts`](https://github.com/pingdotgg/t3code/blob/cd8743eb/apps/server/src/workspace/TaskFolders.ts)), only `.git` is skipped, so a hand-written `.claude/` or `CLAUDE.md` in the project folder would arrive as a symlink. That carrying-over is *inferred*; it wasn't tested. A `t3.json` `worktreeLayout` script can replace the layout. *Not checked:* which `settingSources` T3 passes to the Claude Agent SDK.
- **agent-deck.** It starts the tmux session at the parent folder, passes every repo with `--add-dir` (`instance_cmd_build.go` lines 676–689) and writes a parent `CLAUDE.md`. Going by result C above, that gives every repo's skills, commands and subagents, but no hooks or permission rules.

So the pattern among these tools is a **parent-level config the user writes by hand**, which every task folder inherits, plus whatever reaches Claude without settings. Generating merged settings from each repo would be new to `ws`.

## Sources

- Claude Code docs: [memory](https://code.claude.com/docs/en/memory), [settings](https://code.claude.com/docs/en/settings), [permissions](https://code.claude.com/docs/en/permissions), [skills](https://code.claude.com/docs/en/skills), [sub-agents](https://code.claude.com/docs/en/sub-agents), [hooks](https://code.claude.com/docs/en/hooks), [large codebases](https://code.claude.com/docs/en/large-codebases), [MCP](https://code.claude.com/docs/en/mcp).
- Experiment: Claude Code 2.1.337, 2026-12-06. The test folders were deleted afterwards.
- Repo config read from `~/work/{server,client,tools}/.claude/` on 2026-12-06.
