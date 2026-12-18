# How the workspace list looks and behaves

Type: prototype
Status: resolved

## Question

What should the `ws pick` popup show, and how should it act? Build a rough prototype to react to.

- **Each row:** name, repo, status, branch, last activity, window count, and setup state.
- **Order:** workspaces that need you first, then by priority and most recent change.
- **Keys:** create, remove, rename, resume, and jump to the next workspace that needs you.
- **From [How session status works](07-session-status.md):** the four states with their reasons and icons, grouped *needs you*, *done*, *working*, *idle*. It's a Bubble Tea and Lip Gloss app in a tmux popup, and that ticket has a first sketch. Should an optional sidebar pane reuse the same view?
- **Setup**, from [How setup works](08-setup.md): the last run's result and duration, and a *stale* flag when lockfiles have changed since.
- **Tasks**, from [Names, tasks and task folders](17-names-and-tasks.md): a task's workspaces are grouped together under the task name, with a key to jump between them. A workspace on its own is shown as `repo/name`.
- **Archived and dormant**, from [When a workspace is stale](10-workspace-cleanup.md): archived workspaces are hidden by default, behind a filter or key that shows them. Dormant workspaces (no session, 30 days without activity) get a marker. The keys include archive as well as remove. Disk size stays out of the list; only `ws prune` measures it.
- **Opening it:** how the popup opens (tmux `display-popup` on a key), and how it sits alongside the "needs you" list in the status bar.

## Answer

**`ws pick` is a better `prefix + s`: workspaces grouped by status on the left, and on the right the selected workspace's agents, each with its title, what it waits on and a short recap. You can move into the agents and switch straight to one's window. There's no screen preview. It replaces tmux's session tree on the same key.**

**Why workspace rows:** Yousef works one session per ticket. They create a workspace, switch their tmux session to it, and while it works they move to another through `prefix + s`. So the list is organised by session, as `prefix + s` is, and the agents sit beside it. Only `bench`, `tidy-config` and `add-metrics` run more than one agent.

**The list (left):**
- **Sections:** *needs you*, *done*, *working*, *idle*, each with a count. In each section the workspace waiting longest comes first for *needs you*, otherwise the most recent change.
- **A workspace row:** the status icon (rolled up from its panes), `repo/name` with the repo dimmed, and the most urgent agent's time in its state, right-aligned. No agent count: the detail lists the agents (dropped after trying the prototype, 2026-12-07).
- **A task** is one row, since it has one session.
- **Workspaces with no session, and archived ones,** collapse into one line, "16 with no session or archived (. to show)". `.` shows them, and dormant ones get ☾.

**The detail (right), for the selected workspace:**
- **Its name and status,** with *archived* or ☾ *dormant* when they apply.
- **One line per repo** with its branch, and a setup badge only when setup failed or is stale.
- **One block per agent,** most urgent first:
  - its own title for the conversation (`ai-title` in the transcript), its window name, and its status with the time in it;
  - what it waits on when it needs you (`approval: Bash(…)`, `question`, `turn failed`);
  - the agent's own recap ("※ recap") while it's newer than your last prompt, up to three lines; otherwise your last prompt on one line and its last reply on up to three.
- **Left out:** the screen preview (Yousef doesn't use `prefix + s`'s), the number, ports, window count and setup duration. Those belong in `ws info <name>`.

**Behaviour:**
- **Enter** on a workspace switches to its session, to the window you last used. The picker then hides.
- **`→`, `l` or Tab** moves into the agents. `j`/`k` choose one, and Enter switches straight to its window. `←`, `h`, Tab or Esc go back to the list.
- **`/` filters the side you're on, as you type:** in the list, workspaces by name, branch and agent titles; in the agents, the selected workspace's agents by title, window, reason and recap. Once you stop typing, the filter shows at the top of the side it filters (`/ foo`). Going back to the list clears the agent filter.
- **Esc clears the focused side's filter first.** Without one, Esc in the agents goes back to the list, and Esc in the list leaves the picker.
- **The cursor follows the selected workspace** when rows reorder, not the row number.
- **`n`** moves to the workspace that has needed you longest.
- **Actions on the selected workspace:** `a` archive, `x` remove (asks first, and refuses to lose work), `s` run setup again, `c` create. The agents side has no actions besides switching. Dropped: `R` resume, since Enter on an archived workspace resumes it, and `r` rename, which touches the session, branch and folder and belongs in the CLI if anywhere.
- **The bottom line:** one full-width line, and nothing else at the bottom.
  - It shows only the keys you'd use every time, for where the focus is, with `? keys · esc back` at the right. `?` lists everything else.
  - In the list: `enter switch · → agents · n next waiting · / filter · . show all`. Enter's label says what it will do on the selected row: `switch`, `resume` (archived) or `start` (no session). `→ agents` appears only when the workspace has agents.
  - In the agents: `enter switch to agent · j/k choose · / filter agents · ← back`.
  - `s rerun setup` appears only when the selected workspace's setup failed or is stale. Archive, remove and create stay behind `?`: they come up about once per ticket, and `x` is destructive.
  - The right end reads `esc clear filter` while the focused side has a filter.
  - A filter prompt, a remove confirm or a message takes over the line while it lasts.
  - When the line is too narrow, hints drop from the right of the left group; `? keys · esc back` always stays.
- **Opening it, full screen, from an always-running process** (decided after trying it, 2026-12-07):
  - `ws pick` runs all the time in a hidden tmux session, `_ws`, with no status bar. While hidden it refreshes itself from the state the hooks write, so it's already current when shown.
  - `prefix + s` (in place of `choose-tree -Zs`) records the client, the session it came from and that client's last session, resets the picker to a fresh list, and switches the client to `_ws`.
  - Enter switches on to the chosen session, via the one it came from, so `prefix + L` afterwards goes back there. Esc, `q` or `prefix + s` again return to where you were with the last session restored. The picker never becomes anyone's last session.
  - Measured in the prototype on a test server: opening takes 3–4 ms, and returning takes 16–43 ms with any of the three keys.
- **As a sidebar:** at narrow widths the same view drops to icon, name and age, so the optional sidebar pane reuses it.

**Where titles and reasons come from in `ws`:** every Claude Code hook receives `transcript_path`. The status command can read the transcript's tail when a turn ends and store the latest `ai-title` per pane, so the list never reads transcripts itself. Claude's `away_summary` ("※ recap") is in the same records, as are the last prompt and reply, so the status command stores those per pane too. The prototype found the files through `claude agents --json` instead.

**Ways of opening it tried and not chosen** (all measured in the prototype):
- **A new process in a popup each time**, as workmux, sesh and fzf `--tmux` do: about 50 ms to open, of which 22 ms is tmux opening any popup at all. Esc closes it at once.
- **The always-running picker shown in a popup**, through a nested tmux client (`display-popup -E "TMUX= tmux attach -t _ws"`): about 15 ms to open, but every Esc arrives 500 ms late (1 s in total). Since tmux 3.7 a lone Esc waits at least 500 ms while any terminal query is unanswered (`tty-keys.c` lines 993–1009 at tag 3.8), and a popup never answers the nested client's queries. No tmux setting removes it. No other tool nests a client in a popup. agent-deck and claude-squad instead keep their app running and return to it with Ctrl-Q.

**Layouts tried and not chosen:**
- **G, grouped list with expandable agents:** each row carried its most urgent agent's title, and `→` expanded a session into one row per agent. Chosen first, then replaced by H once the picker went full screen and there was room for recaps beside the list.
- **A, grouped list:** G without the per-agent rows.
- **B, table:** every fact in a column. It could become the plain output of `ws list`, which is for [Rank the features and assemble the spec](16-spec.md).
- **C, list and detail with a live screen preview.**
- **D, inbox:** one card per pane that needs you.
- **E, sections and recap:** a recap for every agent in every workspace. It was too long with seven agents in one session; H shows recaps only for the selected workspace.
- **F, herdr's workspaces and agents panels:** herdr's agents panel suits several agents per task, which isn't how Yousef works.

**Prototype:** branch `prototype/ws-pick` in the `ws` repo (commit `23885b4`, never merged). `go run ./prototype/pick` runs it; `-variant A`…`H` picks a layout (H is the default). It reads real records, tmux sessions, `claude agents --json`, branches and transcripts. Statuses, reasons, setup results and the task are made up. Only Enter in G and H acts, by switching the tmux client. Commit `ca17efb` has layout H with this bottom line. `prototype/pick/install.sh` installs the always-running picker on `prefix + s`, and `install.sh undo` puts the popup back.
