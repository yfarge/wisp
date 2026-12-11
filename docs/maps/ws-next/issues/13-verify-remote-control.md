# Check that Remote Control works for ws sessions

Type: task
Status: closed

## Question

Before phone access is designed, confirm two things by hand:

1. **It works in tmux.** Claude Code Remote Control works for a `claude` running in a `ws` tmux pane:
   - The session shows up in the Claude phone app.
   - Prompts can be answered from the phone and follow-ups sent.
   - Push notifications arrive.
   - The session stays in sync with the pane.
2. **Work allows it.** The work Claude plan has Remote Control enabled, and company policy allows work code transcripts in a claude.ai remote session.

This needs Yousef's account and phone, and possibly an admin. If either check fails, phone access falls back to SSH over Tailscale, and ticket 14 changes accordingly.

## Closed

Ruled out of scope on 2026-12-07: Yousef dropped phone access from this effort, so Remote Control isn't checked or wired up. If it comes back, it's a fresh effort; Remote Control was the planned route, with SSH over Tailscale as the fallback.
