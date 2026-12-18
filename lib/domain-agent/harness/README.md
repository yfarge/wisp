# domain-agent/harness

What wisp knows about each agent harness: the programs that run an agent, such as Claude Code.

`Adapter` has two methods: `Name`, the name the agent table stores, and `Recognises`, which says whether a process's command line, split into words, is that harness's agent. `Adapters()` lists every harness wisp knows: `claude` only. Each harness has its own folder (`claude/`) with its resume command and a task folder's settings; what its processes and command line say (`IsClaude`, `AgentArgs`, `ResumedSession`) is its gateway's (`lib/gateway/claude`).

`caller.Decide` asks `Recognises` of each process from a caller up to and including its pane's first process, or, with no pane on the way, up to pid 1. A recognised one makes the caller an agent (see `../caller/README.md`). Nothing here reads the process table: the caller passes the words.

`wisp agent <harness> --` and wispd's `POST /v1/agents` accept only a harness named here.

To add a harness, add a folder with its adapter and list it in `Adapters()`.
