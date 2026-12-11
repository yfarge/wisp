# Working with coding agents from a phone: T3 Code, Rex, Rune, Orca and Claude Code Remote Control

Date: 2026-12-05. Context: the ws-next map, ticket "Build or adopt". Facts come from each project's docs and source code read on this date. None of the tools were run.

## The question

How does each tool let you work with coding agents from a phone? Specifically, how does the phone connect, what can it do, and is it the same live session as the one on the desk, ideally the Claude Code process running in a `ws` tmux pane?

## Comparison

| | Claude Code Remote Control | Rex | Rune | Orca | T3 Code |
|---|---|---|---|---|---|
| **What the phone is** | A chat view of the same `claude` process | A terminal client onto the Rex server's panes | No phone client. Remote is between desktops | A native app that controls Orca's daemon | A native app that's a client of the T3 server |
| **Phone app** | Claude iOS/Android app, or claude.ai/code | Rex iOS (iOS 26+). Free, closed source | None. SSH plus `rune --tui` is the only route (inferred) | iOS and Android, MIT, beta | iOS and Android, MIT. Web at app.t3.codes |
| **How it connects** | Outbound HTTPS from the CLI to Anthropic, which relays to the phone. No VPN, no inbound ports | Direct over Tailscale (built into the app), SSH, or a VPN you control. No vendor relay found | Embedded Tailscale node coordinated by Unstable Build's Headscale. Your own Tailscale or Headscale also works | Direct over LAN or Tailscale, or Stably's hosted relay (needs an account) | LAN, Tailscale, SSH, or T3 Connect: a Cloudflare relay for the link and sign-in, with traffic over a Cloudflare Tunnel |
| **Encryption** | TLS to Anthropic. The transcript is stored on Anthropic's servers while connected | Tailscale or SSH. Plain HTTP isn't encrypted. No Rex login layer yet | WireGuard (Tailscale) | End-to-end (NaCl box), including over the relay | TLS per hop. Not end-to-end, so Cloudflare can see traffic |
| **Status on the phone** | A session list across machines, with online markers | Activity view: working, blocked, done (OSC 7501) | Tab badges and an inbox on a peer desktop | Working, waiting, done per worktree | Thread status, Live Activities, widget |
| **Push notifications** | Yes: "action required" and "Claude decides" | No, "planned" | No | Yes, through a gateway Stably hosts | Yes, needs T3 Connect and "Publish agent activity" |
| **Answer prompts** | Yes, with approve and deny buttons | By typing into the live terminal | By typing, on a peer desktop | Yes, with buttons in Chat UI | Yes, with approval and question cards |
| **Follow-ups** | Yes, with photos and files | Yes, with a compose box and photos | On a peer desktop | Yes: text, dictation, images | Yes, plus steering and an offline queue |
| **Terminal from the phone** | No. There's no `!` shell from the phone | Yes, the whole point | Not from a phone | Yes | Yes |
| **Same session as the desk** | **Yes**: the same live process, typing from either side | **Yes**: the server owns the terminal | Yes, but only for terminals opened in a shared workspace (inferred) | Yes, but only Orca's own sessions (a PTY in Orca's daemon) | Yes, but only T3's own threads, driven through the Claude Agent SDK rather than the interactive terminal. Terminal sessions can be imported (best effort, last 30 days) |
| **Works with `ws`'s tmux sessions** | **Yes, likely**: it's a property of the `claude` process. Not documented for tmux, so test it | No: it replaces tmux | No: it replaces tmux and the editor | No: sessions must start in Orca | No: sessions must start in T3 |
| **Worktrees and setup** | Not involved | None | Worktree aliases, no setup hook | `orca.yaml` setup, archive and tabs scripts, `.worktreeinclude`, a CLI | `t3.json` setup scripts on create and on settle, auto-cleanup |
| **Open source** | No (Claude Code) | No | GPL-3.0 | MIT | MIT |
| **Maturity** | Claude Code 2.1.337 | iOS and server 1.0 on 2026-12-03. Mac app still a preview | v1.3.4, active | About one release a day, 158k stars | v0.1.14, about 90k stars |

## Three patterns

1. **The phone is a terminal onto the same process.** Rex, Rune's peers, and plain SSH into tmux over Tailscale. It's the same live session and nothing is relayed by a vendor. But you drive Claude's terminal interface on a small screen, and only Rex has push notifications planned.
2. **The phone is a chat view of the same Claude process.** Claude Code Remote Control. It has push notifications, buttons for prompts, and a session list. It works with whatever runs `claude`, including `ws`'s tmux panes. The relay is Anthropic's, and there's no shell from the phone.
3. **A tool owns the sessions, and the phone is its client.** Orca and T3 Code. These have the richest phone apps: status, push notifications, buttons, diffs, a terminal, and new worktrees. But only sessions started inside the tool are visible, so adopting one means leaving tmux and `ws`. T3 Code also replaces Claude's terminal interface with its own interface, driven through the Agent SDK.

## Other findings

- **Claude Code reports its own status (from Rune's docs).** Claude Code 2.1.295 and later emits OSC 7501 by itself, reporting working, waiting for input or done. That could be a status source that needs no hooks. Unverified: whether tmux passes OSC 7501 through or exposes it.
- **Remote Control's limits.** It needs a claude.ai sign-in on Pro, Max, Ultra, Team or Enterprise. On Team or Enterprise an admin must enable it. It's blocked by Bedrock, Vertex or Foundry, a custom `ANTHROPIC_BASE_URL`, and zero-data-retention or HIPAA organizations. `remoteControlAtStartup: true` enables it for every session, and `claude --remote-control <name>` names the session in the phone's list. A stopped `claude` process goes offline until it's resumed.
- **Orca and T3's per-repo setup files** (`orca.yaml`, `t3.json`) are both checked into the repo, the model `ws` chose not to follow.

## Sources

- Claude Code Remote Control: https://code.claude.com/docs/en/remote-control and https://code.claude.com/docs/en/claude-code-on-the-web. Local `claude --help` and `claude remote-control --help` (2.1.337).
- Rex: https://www.superlogical.com/rex/docs/what-is-rex, https://www.superlogical.com/rex/docs/linux/remote-access, https://www.superlogical.com/rex/docs/llms-full.txt, https://www.superlogical.com/updates/rex-available-to-everyone, https://www.superlogical.com/rex/changelog, https://flaviocopes.com/rex.md
- Rune: https://github.com/unstablebuild/rune. Its docs source is `docs/docs/learn/network.md`, `headless.md`, `tailscale.md`, `worktrees.md`, `acp.md`, `terminal/program-status.md`, `terminal/detached-terminals.md` and `agent/claude-code.md`. Code: `internal/runenet/config.go`, `serve.go`.
- Orca: https://github.com/stablyai/orca at d2d8f26. Docs: `docs/site/content/docs/mobile.mdx`, `model/session-restore.mdx`, `model/orca-yaml.mdx`, `model/worktrees.mdx`, `cli/overview.mdx`. Code: `mobile/README.md`, `cloud/README.md`, `mobile/src/transport/encryption/e2ee.ts`, `src/main/claude/claude-stream-json-connection.ts`.
- T3 Code: https://github.com/pingdotgg/t3code at 4b9f2a6. Docs: `docs/internals/01_architecture.md`, `04_environment-auth.md`, `06_t3-connect.md`, `docs/user/remote-access.md`, `mobile-notifications.md`, `welcome-page.md`, `t3-json.md`, `faq.md`. Code: `ClaudeAdapterV2.ts`. Also https://flaviocopes.com/t3-code.md
