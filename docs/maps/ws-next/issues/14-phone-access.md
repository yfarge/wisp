# How phone access is wired

Type: grilling
Status: closed
Blocked by: 07, 13

## Question

Given the result of ticket 13, how does `ws` turn on and name phone access?

- `remoteControlAtStartup`, or `claude --remote-control <workspace>` in the configured Claude window.
- How sessions are named so the phone lists them by workspace, including several Claudes in one workspace.
- Whether `ws`'s own *needs you* notifier should also push to the phone (for example through ntfy), or Remote Control's push notifications are enough.
- The SSH over Tailscale fallback.

## Closed

Ruled out of scope on 2026-12-07: Yousef dropped phone access from this effort, so Remote Control isn't checked or wired up. If it comes back, it's a fresh effort; Remote Control was the planned route, with SSH over Tailscale as the fallback.
