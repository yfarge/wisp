# Telling the user from an agent: what others do

Date: 2026-12-10. This note checks wisp's proposed caller design against the tools, specs and drafts that already deal with agents acting for a user. It doesn't redo the mechanics of peer credentials, ancestry walks and tokens. Those are in [Who is calling](2026-12-10-caller-identity.md), which this note builds on.

## Question

wisp's proposed design, as it stands:

- `wispd` listens on a Unix socket (mode 0600) and checks the peer's user ID.
- When wisp starts an agent it issues a token, `wa1.<agent-id>.<secret>`, in `WISP_AGENT`, in the agent's own process only.
- The daemon walks the caller's parent processes (PID from peer credentials) to see whether a known harness (Claude Code, omp) is an ancestor.
- A caller is an agent if it sends any token or has a harness ancestor. Otherwise it is the user. A token can only restrict.
- Middleware runs `agent.Identify(peer)` once per request and puts the actor in `context.Context`. Code that finds no actor fails closed.
- There is no identity or token for the user.

Is that standard practice? Where does it differ, and is there a more standard design?

## Terms

- **Harness**, **ancestry**, **agent token**, **actor**, **attended**: as defined in [Who is calling](2026-12-10-caller-identity.md#terms).
- **Detection variable**: an environment variable a harness sets in the commands it runs, so those commands can tell they run under an agent (`CLAUDECODE`, `AI_AGENT`, ...).
- **Delegation**: the agent acts for the user and keeps its own identity. RFC 8693 contrasts it with impersonation, where the agent is indistinguishable from the user.

## Method

Read as data, never built or run. Packages were unpacked from npm; repos were read through the GitHub API or a shallow clone, pinned to the commit read.

| Source | What for | Version or commit |
|---|---|---|
| [`@vercel/detect-agent`](https://www.npmjs.com/package/@vercel/detect-agent) (`dist/index.js`, `README.md`) | What a detection library checks | 1.2.7 |
| [`std-env`](https://www.npmjs.com/package/std-env) (`dist/index.mjs`) | Same | 4.3.0 |
| [`am-i-vibing`](https://www.npmjs.com/package/am-i-vibing) (`dist/detector-*.mjs`, `README.md`) | Same, with an opt-in process-tree check | 0.5.0 |
| [cli/cli](https://github.com/cli/cli/tree/ba1007a6a81227d9f4b7980fa89f5978ee1e9414) | How `gh` detects agents and what it changes | `ba1007a` |
| [`prisma`](https://www.npmjs.com/package/prisma) (`build/index.js`) | A CLI that refuses an action to agents | 6.19.0 |
| [openai/codex](https://github.com/openai/codex/tree/bd7e23d85fa559dd5f9d0017dd03bc2a5f639d1b) | What Codex sets and scrubs in tool calls | `bd7e23d` |
| [google-gemini/gemini-cli](https://github.com/google-gemini/gemini-cli/tree/35ffa2f5c33482848418bda71b8e3585b93d2d6b) | What Gemini CLI sets | `35ffa2f` |
| [agentsmd/agents.md#136](https://github.com/agentsmd/agents.md/issues/136) | The `AI_AGENT` proposal, last verified by its author 2026-10-02 | issue, open |
| [RFC 8693](https://www.rfc-editor.org/rfc/rfc8693) | Token exchange, `act` claim | RFC |
| [draft-ietf-wimse-aims-01](https://www.ietf.org/archive/id/draft-ietf-wimse-aims-01.txt), [draft-klrc-aiagent-auth-03](https://www.ietf.org/archive/id/draft-klrc-aiagent-auth-03.txt) | The IETF draft on agent authentication | 2026-11-02, 2026-07-06 |
| [draft-oauth-ai-agents-on-behalf-of-user-02](https://www.ietf.org/archive/id/draft-oauth-ai-agents-on-behalf-of-user-02.txt) | An OAuth extension for agents acting for a user | 2025-08-26, expired |
| [MCP authorization](https://modelcontextprotocol.io/specification/latest/basic/authorization) | MCP's model | spec 2026-07-28 |
| [grpc/grpc-go](https://github.com/grpc/grpc-go/tree/20fda5efa873f306ed63b31bda7c8c2c87399062), [kubernetes/kubernetes](https://github.com/kubernetes/kubernetes/tree/b63bb470f728d1215ebf2aa9c11c91ca3cdcd210) | Where servers put the principal | `20fda5e`, `b63bb47` |
| Go standard library, `src/context/context.go`, `src/net/http/server.go` | Go's guidance on context values | go1.27.3 |

Docs read on 2026-12-09: Claude Code [env vars](https://code.claude.com/docs/en/env-vars) and [CHANGELOG](https://github.com/anthropics/claude-code/blob/main/CHANGELOG.md); GitHub's [Copilot cloud agent risks and mitigations](https://docs.github.com/en/copilot/concepts/agents/cloud-agent/risks-and-mitigations) and [GitHub App user access tokens](https://docs.github.com/en/apps/creating-github-apps/authenticating-with-a-github-app/authenticating-with-a-github-app-on-behalf-of-a-user); [SPIRE concepts](https://spiffe.io/docs/latest/spire-about/spire-concepts/) and the [unix workload attestor](https://github.com/spiffe/spire/blob/main/doc/plugin_agent_workloadattestor_unix.md); [polkit(8)](https://polkit.pages.freedesktop.org/polkit/polkit.8.html) and [PolkitUnixProcess](https://polkit.pages.freedesktop.org/polkit/PolkitUnixProcess.html); Docker's [security](https://docs.docker.com/engine/security/) and [authorization plugins](https://docs.docker.com/engine/extend/plugins_authorization/); 1Password's [CLI app integration security](https://www.1password.dev/cli/app-integration-security/) and [1Password for Claude security](https://support.1password.com/1password-claude-security/); Kubernetes [authentication](https://kubernetes.io/docs/reference/access-authn-authz/authentication/); NestJS [guards](https://docs.nestjs.com/guards). Not read: containerd's server code; the OpenID Foundation's agent identity papers.

## Summary

**Every tool that detects agents does it with environment variables, and the emerging standard says not to trust them.** Claude Code, Gemini CLI, Codex, VS Code Copilot and others set a variable in the commands they run. Detection libraries (`@vercel/detect-agent`, `std-env`, `am-i-vibing`) and `gh` read `AI_AGENT` first, then a list of vendor variables. The open proposal to standardize `AI_AGENT` says consumers "MUST NOT use it for authorization or to skip confirmations. It is an unauthenticated hint." Only `am-i-vibing` can also look at the process tree, and it's off by default.

**Tools use the signal for output and hints. One uses it to refuse.** `gh` turns off its spinner, adds `Agent/<name>` to its User-Agent and prints hints. Prisma 6 refuses `migrate reset` and similar commands when it sees an agent variable, until the agent reruns with a consent variable whose value it fills in itself. That is a guardrail against mistakes, not a security boundary. wisp's agent rules are the same kind of guardrail.

**The identity standards keep both parties: the user and the agent.** RFC 8693 defines delegation as "A is an agent for B" and records it as `sub` (the user) plus `act` (the agent). The IETF's agent draft (AIMS) gives the agent its own workload identity and puts the user in `sub`. GitHub authors Copilot's commits as Copilot with the requester as co-author. A GitHub App acting for a user can do only what both the user and the app may do. 1Password enrolls each Claude agent session as its own identity. None of them models "agent" and "user" as two values of one field.

**Local daemons decide from kernel facts, not from what the caller says.** SPIRE's agent "interrogates the node's kernel to identify the process ID of the caller". polkit treats the caller as untrusted and identifies a process by PID plus start time (or a pidfd). 1Password ties CLI approval to the terminal plus its start time. tailscale reads peer credentials once per connection. For sensitive actions, polkit and 1Password ask for positive evidence of a present human (an active local session, a prompt), not just the absence of other evidence.

**Identifying at the edge and passing the principal in context is the norm, in Go too.** Go's own `context` docs use "Package user defines a User type that's stored in Contexts" as their example. Kubernetes' `WithAuthentication` filter puts `user.Info` into the request context; gRPC puts the peer there. Authorization runs later, next to the operation (NestJS guards, Kubernetes' separate `WithAuthorization` filter, tailscale's per-handler `PermitWrite`).

**Verdict in one paragraph.** wisp's design is in line with practice on four of five points: the daemon decides from kernel evidence; it identifies once at the edge and passes the actor in context; tokens only restrict; and unverifiable evidence lowers rights. It differs in two places. First, its actor is either "user" or "agent", where every standard records *both*: the user the work is for, and the agent doing it. Second, the user is whatever is left when no agent evidence is found, and that leftover gets the most dangerous actions. The fix for the first is a shape change, not a protocol: an actor with an always-present subject and an optional agent, like `sub` plus `act`. The fix for the second is to require positive evidence of a present user (wisp's "attended") for the actions agents may not run, as polkit does with `allow_active`. A token for the user, or OAuth itself, would not help on one machine under one OS account.

## 1. How tools detect an agent

### What harnesses set

| Harness | Variables set in the commands it runs | Source |
|---|---|---|
| Claude Code | `CLAUDECODE=1` (also in IDE integrated terminals), `CLAUDE_CODE_CHILD_SESSION=1`, `CLAUDE_CODE_SESSION_ID`, `AI_AGENT=claude-code_<version>_agent` | [env vars](https://code.claude.com/docs/en/env-vars); `AI_AGENT` added in 2.1.120: "Set `AI_AGENT` environment variable for subprocesses so `gh` can attribute traffic to Claude Code" ([CHANGELOG](https://github.com/anthropics/claude-code/blob/main/CHANGELOG.md)) |
| Codex | `CODEX_SANDBOX=seatbelt` when sandboxed, `CODEX_THREAD_ID`, `CODEX_TOOL_CALL_ID` | [spawn.rs L26](https://github.com/openai/codex/blob/bd7e23d85fa559dd5f9d0017dd03bc2a5f639d1b/codex-rs/core/src/spawn.rs#L26), [shell_environment.rs L6-8](https://github.com/openai/codex/blob/bd7e23d85fa559dd5f9d0017dd03bc2a5f639d1b/codex-rs/protocol/src/shell_environment.rs#L6-L8) |
| Gemini CLI | `GEMINI_CLI=1`, `GEMINI_CLI_IN_SHELL`, plus `PAGER=cat` | [shellExecutionService.ts L74-84, L602-610](https://github.com/google-gemini/gemini-cli/blob/35ffa2f5c33482848418bda71b8e3585b93d2d6b/packages/core/src/services/shellExecutionService.ts#L74-L84) |
| VS Code Copilot | `AI_AGENT=github_copilot_vscode_agent`, `COPILOT_AGENT=1`, in agent terminals only | [microsoft/vscode#320129](https://github.com/microsoft/vscode/pull/320129), merged 2026-06-05 |
| Copilot CLI, Cursor, Augment, OpenCode, pi, Crush, Aider | `COPILOT_CLI=1`; `CURSOR_AGENT`; `AUGMENT_AGENT=1`; `OPENCODE=1` and `AI_AGENT=opencode`; `PI_CODING_AGENT=true` and `AI_AGENT=pi`; `CRUSH=1`, `AI_AGENT=crush`; Aider sets nothing of its own | the producer table in [agents.md#136](https://github.com/agentsmd/agents.md/issues/136), not checked one by one here |
| omp | `OMP_BASH_SESSION=<session>@<pid>` | [Who is calling, omp](2026-12-10-caller-identity.md#omp) |

Two harnesses do more than mark their commands. Codex lists "Environment variables that model-reachable child processes must not inherit" (its own identity and federation credentials) and strips them from tool calls ([shell_environment.rs L18-29](https://github.com/openai/codex/blob/bd7e23d85fa559dd5f9d0017dd03bc2a5f639d1b/codex-rs/protocol/src/shell_environment.rs#L18-L29)). Claude Code's inbox socket checks a per-session token or process evidence ([Who is calling, Claude Code](2026-12-10-caller-identity.md#claude-code)).

### What detectors check

- **`@vercel/detect-agent` 1.2.7** (`dist/index.js`, `determineAgent`): `AI_AGENT` first, any non-empty value. Then `CURSOR_TRACE_ID`, `CURSOR_AGENT`, `GEMINI_CLI`, `CODEX_SANDBOX`/`CODEX_CI`/`CODEX_THREAD_ID`, `ANTIGRAVITY_AGENT`, `AUGMENT_AGENT`, `OPENCODE`, `CLAUDECODE`/`CLAUDE_CODE`, `REPL_ID`, `COPILOT_*`, and finally whether the file `/opt/.devin` exists. Its README says "We're promoting `AI_AGENT` as a universal environment variable standard."
- **`std-env` 4.3.0** (`dist/index.mjs`, `detectAgent`): `AI_AGENT` first, then a table of vendor variables, plus regex matches on `PATH` (pi), `EDITOR` (Devin) and `TERM_PROGRAM` (Kiro).
- **`am-i-vibing` 0.5.0**: vendor variables, some only in combination (Cursor's agent is `CURSOR_TRACE_ID` *and* `PAGER="head -n 10000 | cat"`; Zed's agent is `TERM_PROGRAM=zed` *and* `PAGER=cat`). It is the only one with a process-tree check, which is "off by default" because reading the tree "spawns a subprocess and is meaningfully slow on Windows". Its README warns: "There may be false positives, such as if a user directly runs a command in an terminal opened by an AI tool."
- **`gh`** ([internal/agents/detect.go L44-137](https://github.com/cli/cli/blob/ba1007a6a81227d9f4b7980fa89f5978ee1e9414/internal/agents/detect.go#L44-L137)): `AI_AGENT` first ("the most specific signal"), checked against `^[a-zA-Z0-9_-]+$` so it is safe in a header; then vendor variables, ordered so that harnesses that also set `CLAUDECODE` (Amp, Cowork) win over Claude Code.

None of them can tell a user's own shell in an agent-tainted environment from an agent. `gh` notes `REPL_ID` is "a broad, low-confidence signal"; the `AI_AGENT` proposal notes that "`CLAUDECODE` is also set in Claude Code IDE terminals ... both cause false positives when used alone."

### The proposed standard: `AI_AGENT`

[agents.md#136](https://github.com/agentsmd/agents.md/issues/136), open since 2026-01-08, proposes:

- Producers "MUST set `AI_AGENT` in the environment of every command they spawn", "SHOULD NOT overwrite an inherited `AI_AGENT` set by another agent: the outermost agent wins."
- Consumers "MUST treat any non-empty value other than `0`, `false`, `no`, `off` as 'running under an agent'" and "MUST NOT use it for authorization or to skip confirmations. It is an unauthenticated hint."
- Security: "Anything in the process tree can set it, and prompt injection can poison environment variables." "Never auto-confirm destructive actions because an agent is detected."
- Out of scope: "Per-agent identity in multi-agent runs". It points to session IDs (`CLAUDE_CODE_SESSION_ID`, `CODEX_THREAD_ID`) and W3C `TRACEPARENT`.
- Open question 2 is wisp's problem: "Terminal multiplexers and agent-in-agent setups can leak a stale value."

`AGENT` lost: Claude Code closed the request for `AGENT=claude` ([anthropics/claude-code#24838](https://github.com/anthropics/claude-code/issues/24838), closed 2026-03-30), and the issue lists four incompatible ways consumers read `AGENT`.

## 2. What tools do with the signal

**`gh`: output and attribution only.** It disables the spinner ([cmd.go L422-423](https://github.com/cli/cli/blob/ba1007a6a81227d9f4b7980fa89f5978ee1e9414/internal/ghcmd/cmd.go#L422-L423)), adds `Agent/<name>` to the User-Agent ([api/http_client.go L85-86](https://github.com/cli/cli/blob/ba1007a6a81227d9f4b7980fa89f5978ee1e9414/api/http_client.go#L85-L86)), records it in telemetry ([cmd.go L76](https://github.com/cli/cli/blob/ba1007a6a81227d9f4b7980fa89f5978ee1e9414/internal/ghcmd/cmd.go#L76)), and prints hints after `pr create`, `pr view`, `run view` and `api`. It refuses nothing.

**Prisma 6: refuses destructive commands to agents.** `prisma` 6.19.0 `build/index.js` checks `CLAUDECODE`, `GEMINI_CLI`, `CURSOR_AGENT`, `OR_APP_NAME==="Aider"`, `REPLIT_CLI` and `CODEX_SANDBOX==="seatbelt"`. If one is set and `PRISMA_USER_CONSENT_FOR_DANGEROUS_AI_ACTION` isn't, it throws a message addressed to the agent: "As an AI agent, you are forbidden from performing this action without an explicit consent and review by the user." The agent may rerun with the variable set to "the exact text of the user's message in which they consented". The debug log calls that "AI agent asserts that user consented". So the agent can lift the block by itself; it is a speed bump for mistakes. Prisma's docs list `migrate reset`, `db push --force-reset` and `db push --accept-data-loss` as covered ([docs](https://www.prisma.io/docs/cli/v7/migrate/reset)).

**Security versus convenience.** No tool found uses a detection variable as a security boundary, and the proposed standard forbids it. The only safe use for access decisions is the one wisp already proposes: a signal that can only *lower* rights, so forging it gains nothing.

## 3. Identity standards for an agent acting for a user

### RFC 8693: delegation and the `act` claim

[RFC 8693 §1.1](https://www.rfc-editor.org/rfc/rfc8693#section-1.1): "When principal A impersonates principal B, A is given all the rights that B has within some defined rights context and is indistinguishable from B." With delegation, "principal A still has its own identity separate from B, and it is explicitly understood that while B may have delegated some of its rights to A, any actions taken are being taken by A representing B. In a sense, A is an agent for B."

[§4.1](https://www.rfc-editor.org/rfc/rfc8693#section-4.1): the `act` claim "provides a means within a JWT to express that delegation has occurred and identify the acting party". The token's own claims are about the user (`"sub":"user@example.com"`), and `act` names the current actor. Nested `act` claims record a chain, but "For the purpose of applying access control policy, the consumer of a token MUST only consider the token's top-level claims and the party identified as the current actor".

wisp today is *impersonation*: the agent runs as the same OS user, and only wisp's evidence tells them apart. The proposed design moves to *delegation*: the agent has its own ID and fewer rights.

### IETF: the agent is its own workload, the user is `sub`

[draft-ietf-wimse-aims-01](https://www.ietf.org/archive/id/draft-ietf-wimse-aims-01.txt) ("AI Identity Management System", WIMSE working group, 2026-11-02; authors from Defakto, AWS, Zscaler, Ping, OpenAI and Okta) replaced [draft-klrc-aiagent-auth](https://datatracker.ietf.org/doc/draft-klrc-aiagent-auth/). It defines no new protocol; it applies WIMSE, SPIFFE and OAuth.

- The agent is "a workload that needs an identifier and credentials" and "MUST be assigned exactly one WIMSE identifier, which MAY be a SPIFFE ID" (klrc-03 §4, §6; the same text is in aims-01).
- Acting for a user: "the User or System needs to delegate authority to the AI Agent, and the User or System context is preserved and used as input to authorization decisions and recorded in audit trails" (§4). The access token carries the agent as `client_id` and "the User or System identifier is conveyed in the 'sub' claim" (§10).
- Audit events "MUST record" at least the "authenticated agent identifier" and the "delegated subject (user or system), when present", plus the action and decision (§11).
- "The Large Language Model MUST NOT have access to an agent's credentials" (klrc-03 §8). The agent "MUST NOT treat local UI confirmation alone as sufficient authorization" (klrc-03 §10.7).
- Nothing about agents on the same machine as the user.

[draft-oauth-ai-agents-on-behalf-of-user-02](https://www.ietf.org/archive/id/draft-oauth-ai-agents-on-behalf-of-user-02.txt) (WSO2, expired 2026-02-27) is the `act` version: the access token has `"sub": "user-456"` and `"act": {"sub": "actor-finance-v1"}`, and "Resource Servers consuming this token can inspect the sub claim to identify the user and the act.sub claim to identify the specific actor". Many more individual drafts exist (datatracker lists `draft-ni-wimse-ai-agent-identity`, `draft-sharif-openid-agent-identity` and others); none is adopted beyond AIMS. [draft-ietf-oauth-identity-chaining](https://datatracker.ietf.org/doc/draft-ietf-oauth-identity-chaining/) (rev 17, 2026-12-09) is about crossing trust domains, not agents.

### MCP: OAuth for remote servers, the environment for local ones

The MCP client "acts as an OAuth 2.1 client, making protected resource requests on behalf of a resource owner." For local servers: "Implementations using an STDIO transport SHOULD NOT follow this specification, and instead retrieve credentials from the environment." Servers "MUST NOT accept or transit any other tokens" ([authorization, spec 2026-07-28](https://modelcontextprotocol.io/specification/latest/basic/authorization)). So MCP gives the agent no identity of its own beyond the OAuth client, and leaves local trust to the environment.

### GitHub: the user with a narrower token, or the agent as its own app

- **App acting for a user.** "The app can only access resources that the user has access to", "only ... resources that it has permission to access", and "A token cannot grant additional access capabilities to a user." Requests "will be attributed to that user", the UI shows "the user's avatar photo along with the app's identicon badge", and the audit log lists "the user as the actor" with access type "GitHub App user-to-server token" ([docs](https://docs.github.com/en/apps/creating-github-apps/authenticating-with-a-github-app/authenticating-with-a-github-app-on-behalf-of-a-user)). This is the restrict-only model: the user's identity, narrowed by the app.
- **Copilot cloud agent.** It opens pull requests "under its own app identity". Its "commits are authored by Copilot, with the developer who assigned the issue or requested the change" as co-author. It "can only push to" a new `copilot/` branch. GitHub "Prevents the user who asked Copilot cloud agent to create a pull request from approving it" ([risks and mitigations](https://docs.github.com/en/copilot/concepts/agents/cloud-agent/risks-and-mitigations)). Both parties are recorded, and some actions are held back for a human who isn't the requester.

### SPIFFE: identity from attestation, not from a claim

SPIRE's workload attestation asks "Who is this process?" and "The agent interrogates the node's kernel to identify the process ID of the caller", then attestors "use the process ID to discover additional information about the workload" ([SPIRE concepts](https://spiffe.io/docs/latest/spire-about/spire-concepts/)). The unix attestor's selectors are uid, gid, groups, binary path and binary SHA-256 ([plugin doc](https://github.com/spiffe/spire/blob/main/doc/plugin_agent_workloadattestor_unix.md)). It gives one identity per workload, so two processes of the same binary under the same user get the same ID. That is why wisp's per-agent token is still needed.

### Separate principal or restricted user?

| Model | User recorded | Agent recorded | Agent's rights |
|---|---|---|---|
| RFC 8693 delegation (`act`) | `sub` | `act.sub` | what the issuer grants for that pair |
| AIMS | `sub` | `client_id`, own WIMSE ID | own scopes, for the user |
| GitHub App user token | actor | app badge | user's ∩ app's |
| Copilot cloud agent | co-author | author, own app | own app; can't approve |
| 1Password for Claude | the account | each agent session | only items a human approved |
| MCP | resource owner | OAuth client | scopes |
| wisp proposed | only when there is no agent | agent ID | user's minus agent rules |

Every row except wisp keeps the user in the record when an agent acts.

## 4. Local daemons

- **polkit.** Mechanisms "typically treat the subject as untrusted" ([polkit(8)](https://polkit.pages.freedesktop.org/polkit/polkit.8.html)). A process subject needs "both the process id and the start time of the process", or a pidfd; PID alone "is now known broken" ([PolkitUnixProcess](https://polkit.pages.freedesktop.org/polkit/PolkitUnixProcess.html)). Each action declares implicit rights separately for `allow_any`, `allow_inactive` and `allow_active` ("clients in active sessions on local consoles"), with values such as `auth_self` and `auth_admin_keep` (kept "for a brief period (e.g. five minutes)"). Rules can read the subject's `pid`, `user`, `seat`, `session`, `local` and `active`. So the same user gets different rights depending on whether there is evidence of a person at the console.
- **1Password CLI.** The desktop app approves the CLI per terminal session: on macOS and Linux "an ID that's based on the current `tty`, plus the start time". It "extends to sub-shell processes in that window", expires "after 10 minutes of inactivity", and has "a hard limit of 12 hours". On macOS it verifies the CLI's code signature; on Linux it checks the caller's group ([app integration security](https://www.1password.dev/cli/app-integration-security/)). A Claude Code tool call runs without a controlling terminal ([Who is calling, Method](2026-12-10-caller-identity.md#method)), so it can't ride on the user's terminal approval.
- **1Password for Claude.** Claude is identified by OS code signing ("Requests from any other process are rejected"). "It enrolls each agent session individually." "A human approves every credential release", "There are no standing approvals: a new agent session means a new prompt", and "1Password treats every field of that request as an untrusted claim." After pairing it "relies on [the Claude app] to accurately represent its agent sessions" ([security](https://support.1password.com/1password-claude-security/)). This is the closest local precedent for per-agent identity, and it puts a human prompt in front of every sensitive grant.
- **Docker.** "Only trusted users should be allowed to control your Docker daemon", using "traditional Unix permission checks to limit access to the control socket" ([security](https://docs.docker.com/engine/security/)). Authorization plugins get only a user name and method, from a TLS certificate: "no user credentials or tokens are passed" ([authz plugins](https://docs.docker.com/engine/extend/plugins_authorization/)). Over the Unix socket every caller is the same.
- **tailscale, ssh-agent.** Covered in [Who is calling](2026-12-10-caller-identity.md#tailscale-identity-per-connection-permissions-per-actor): tailscale builds an actor from peer credentials once per connection and stores it in the request context; ssh-agent trusts the socket and can ask the human per use (`ssh-add -c`).

The pattern: the socket's owner is the user, and that is the user's credential. Finer distinctions come from kernel facts (PID plus start time, terminal, session, code signature), never from what the client says. For sensitive actions, polkit and 1Password want positive evidence of a person, not the absence of a machine.

## 5. Where identification happens in servers

- **Go's guidance.** "Use context Values only for request-scoped data that transits processes and APIs, not for passing optional parameters to functions." The `Context.Value` doc's worked example is a user: "Package user defines a User type that's stored in Contexts", with an unexported key type and `NewContext`/`FromContext` accessors. Keys "should not be of type string or any other built-in type" (go1.27.3 `src/context/context.go` L50-51, L122-160, L718-725). `http.Server.ConnContext` "optionally specifies a function that modifies the context used for a new connection" (`src/net/http/server.go` L3164-3168), which is where tailscale builds its actor.
- **Kubernetes.** `WithAuthentication` authenticates, then `req.WithContext(genericapirequest.WithUser(req.Context(), resp.User))` ([authentication.go L46, L123](https://github.com/kubernetes/kubernetes/blob/b63bb470f728d1215ebf2aa9c11c91ca3cdcd210/staging/src/k8s.io/apiserver/pkg/endpoints/filters/authentication.go#L46)). Impersonation, audit and authorization are separate filters after it ([config.go L1091-1132](https://github.com/kubernetes/kubernetes/blob/b63bb470f728d1215ebf2aa9c11c91ca3cdcd210/staging/src/k8s.io/apiserver/pkg/server/config.go#L1091-L1132)). A request no authenticator accepts becomes `system:anonymous` in `system:unauthenticated`, the least-privileged principal ([authentication](https://kubernetes.io/docs/reference/access-authn-authz/authentication/)).
- **gRPC.** The transport puts a `Peer` (address and `AuthInfo`) in the context; handlers read it with `peer.FromContext` ([peer.go](https://github.com/grpc/grpc-go/blob/20fda5efa873f306ed63b31bda7c8c2c87399062/peer/peer.go)). The `authz` example checks a token in an interceptor and maps it to roles per method ([examples/features/authz](https://github.com/grpc/grpc-go/blob/20fda5efa873f306ed63b31bda7c8c2c87399062/examples/features/authz/README.md)).
- **NestJS.** It is "common practice to attach the authorized user to the `request` object", but authorization goes in guards because "Middleware ... is context-blind by nature: it doesn't know which handler will be executed after it calls `next()`." "Guards are executed after all middleware, but before any interceptor or pipe" ([guards](https://docs.nestjs.com/guards)).

The split everywhere: identify once at the edge and attach the principal to the request; decide per operation, where the operation is known.

## Verdict for wisp

### In line with practice

1. **The daemon decides, from kernel evidence.** Same as SPIRE, polkit, tailscale and 1Password. Environment variables are hints, as the `AI_AGENT` proposal and every detector's caveats say.
2. **Identify once at the edge, actor in context, typed accessor.** This is Go's own example, Kubernetes' filter chain, gRPC's peer and tailscale's `ConnContext`. Peer credentials belong to the connection, so the ancestry part can be resolved per connection as tailscale does; the token header is per request.
3. **Tokens only restrict.** Same rule as GitHub's user-to-server tokens ("A token cannot grant additional access capabilities to a user") and Claude Code's inbox (unverified means fewer rights). A forged or stray token only hurts its holder.
4. **Unverifiable evidence lowers rights; a missing actor fails closed.** Same direction as Kubernetes' anonymous principal and Claude Code's inbox.
5. **No user token.** Nothing local issues one. The user's credential is the socket's owner check, as in Docker, tailscale and ssh-agent. On one OS account, a user token in a file or variable is readable by the agent, so it would prove nothing.

### Where it diverges

1. **The actor is "user" or "agent", not "user, and maybe an agent".** RFC 8693, AIMS, the on-behalf-of draft, GitHub and 1Password all record the user the work is for *and* the agent doing it. AIMS makes both mandatory audit fields.
2. **The user is a leftover, and the leftover gets the dangerous actions.** When no token and no harness ancestor are found, the caller gets archive, remove and migrate. Ordinary user rights by default are standard for a local daemon. But polkit (`allow_active`), 1Password (tty plus start time, a prompt per grant) and Copilot (the requester can't approve) all ask for positive evidence of a person before the sensitive step. The known gaps in [Who is calling](2026-12-10-caller-identity.md#weaknesses-and-what-covers-each) (a detached process with no token; `tmux run-shell`) all land on that leftover.
3. **`CLAUDECODE` as the only signal (today).** Every detector and the proposal call it a false positive in IDE terminals. `AI_AGENT` is now the common variable, and wisp reads neither in the proposed design.

### What to change

1. **Shape the actor like `sub` plus `act`.** `Actor{User: uid (always), Agent: *AgentRef (id, kind, task; nil for the user), Evidence, Attended bool}`. Agent rules apply when `Agent != nil`. Events record both, which gives AIMS's two audit fields for free. Keep the token format and the protocol; OAuth, token exchange and JWTs add nothing on one host with one issuer and one verifier, and MCP's own spec sends local transports to the environment instead.
2. **Require positive evidence for the actions agents may not run.** Allow archive, remove, migrate and `--force` only when the actor is the user *and* attended (the caller is in the foreground process group of a pane's terminal or another real terminal). This is polkit's `allow_active`. Claude Code tool calls have no controlling terminal, so it is a strong separating fact, and it closes the "detached and tokenless" gap for exactly the actions that matter. Unattended user callers (tmux key bindings, the status line) keep everything else. A tmux binding that needs one of these actions can open `display-popup`, which has a terminal.
3. **Read `AI_AGENT` as one more restrict-only hint.** It catches harnesses wisp doesn't know by ancestry and that set it (VS Code Copilot, OpenCode, pi, Crush, OpenHands; Codex has an open request). It never makes anyone the user. Keep `AI_AGENT` out of tmux's environment the way `tmux.KeepAgentOut` keeps out `CLAUDECODE` today (`tmux/tmux.go:16-41` at `1e4fc40`); otherwise a stray value puts the user's own panes under agent rules (agents.md#136, open question 2). Drop `CLAUDECODE` as a signal on its own.
4. **Authorize next to the operation, not in the middleware.** The middleware identifies and attaches the actor. One adapter in each handler reads it with `FromContext` and fails closed if it is missing, then passes it explicitly, as the layered design already does (`Input.Actor`, `access.Check(actor, resource, action, facts)` in [the design](../design/2026-12-09-wisp-layered-architecture-design.md)). Domain code doesn't read the actor from the context. That keeps Go's rule that context values aren't for passing parameters, and NestJS's middleware/guard split.
5. **Name it after its domain.** The design gives the actor to domain-access ("Who is calling: a token, or a harness among the caller's parent processes"). `access.Identify(peer, hints)` matches that better than `agent.Identify(peer)`, since it also decides who the user is.

## Open questions

1. Does Claude Code set `AI_AGENT` in IDE integrated terminals, as it does `CLAUDECODE`? The docs don't say. If it does, reading `AI_AGENT` from a VS Code terminal restricts the user.
2. Does any wisp flow need one of the refused actions from a caller with no terminal (a hook, `_purge`, a tmux binding without a popup)? If so, it needs its own rule rather than an exception to "attended".
3. Would a confirmation the agent can't answer (a tmux popup the user must accept, like `ssh-add -c` or polkit's `auth_self`) be a better gate than "attended" for `remove` and `migrate`? It costs a keystroke and closes the `send-keys` gap only if the popup can't be driven by `send-keys` too.
