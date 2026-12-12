# wisp docs

- `design/`: designs and their step-by-step plans, dated. Start with `2026-12-09-wisp-layered-architecture-design.md`, which sets out the layers, domains and daemon; the `stage-*` plans build it.
- `research/`: notes behind the design decisions: how other tools handle worktrees, setup, status and restore, Go layering, journals for resumable flows, daemons, and telling users from agents.
- `maps/ws-next/`: the map that chose to keep `ws` rather than adopt or fork another tool, with one ticket per question in `issues/`: the research on other tools, then the decisions on status, setup, ports and databases, cleanup, the picker, restore, the state database, and tasks.
- `erds/`: `ws-next.md`, the spec the map produced: status, setup in a window, a live picker and restore, built in eight milestones.
- `notes/`: short status notes, such as the summary of the overnight build of the first stages.
- `plans/`: the early designs and plans, from when the tool was `wt` and then `ws`.
- `superpowers/`: the spec and plan for the restructure that renamed `wt` to `ws`.
- `diagrams/`: command flows of the early `wt`.
