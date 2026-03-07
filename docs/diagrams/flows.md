# wt Command Flows

## Creation Flow (`wt create <branch> [base-ref]`)

```mermaid
flowchart TD
    A[wt create branch-name base-ref] --> B[Load config]
    B --> C[Init plugin manager]
    C --> D[Resolve base ref:<br/>CLI arg → config default → HEAD]
    D --> E[Validate git repo]

    E --> F[branch.Create<br/><i>idempotent</i>]
    F --> G[🪝 after-branch-create]

    G --> H[worktree.Create<br/><i>idempotent</i>]
    H --> I{Worktree<br/>new?}
    I -- yes --> J[Run setup commands<br/><i>in worktree dir</i>]
    I -- no --> K[🪝 after-worktree-create]
    J --> K

    K --> L[setupTmuxSession<br/><i>idempotent</i>]
    L --> M{Session<br/>new?}
    M -- yes --> N[Create windows:<br/>editor, claude, terminal]
    M -- no --> O[🪝 after-session-create]
    N --> O

    O --> P[tmux.AttachOrSwitch]
    P --> Q((User in session))

    style F fill:#d4edda
    style H fill:#d4edda
    style L fill:#d4edda
    style G fill:#fff3cd
    style K fill:#fff3cd
    style O fill:#fff3cd
    style Q fill:#cce5ff
```

## Deletion Flow — Current (`wt delete <branch>`)

```mermaid
flowchart TD
    A[wt delete branch-name] --> B[Ignore SIGHUP]
    B --> C[Load config + init plugins]
    C --> D[chdir to main repo root]

    D --> E{branch.IsMerged?}
    E -- yes --> F[deleteBranch = true]
    E -- no --> G[Prompt: delete anyway?]
    G -- y --> F
    G -- n --> H[deleteBranch = false]

    F --> I[Switch away from session]
    H --> I
    I --> J[🪝 before-session-kill]
    J --> K[❌ Kill tmux session<br/><b>terminal dies here</b>]

    K --> L[Remove worktree]
    L --> M[🪝 after-worktree-remove]

    M --> N{deleteBranch?}
    N -- yes --> O[🪝 before-branch-delete]
    O --> P[Delete branch]
    P --> Q[Print result<br/><i>⚠️ invisible — dead PTY</i>]
    N -- no --> Q

    Q --> R((Done<br/><i>user saw nothing<br/>after step K</i>))

    style K fill:#f8d7da
    style Q fill:#f8d7da
    style R fill:#f8d7da
    style E fill:#fff3cd
    style G fill:#fff3cd
    style J fill:#fff3cd
    style M fill:#fff3cd
    style O fill:#fff3cd
```

## Deletion Flow — Proposed Fix

```mermaid
flowchart TD
    A[wt delete branch-name] --> B[Ignore SIGHUP]
    B --> C[Load config + init plugins]
    C --> D[chdir to main repo root<br/><i>fixes HEAD context + survives removal</i>]

    D --> E{branch.IsMerged?<br/><i>now checks against main HEAD</i>}
    E -- yes --> F[deleteBranch = true]
    E -- no --> G[✅ Prompt: delete anyway?<br/><i>terminal alive</i>]
    G -- y --> F
    G -- n --> H[deleteBranch = false]

    F --> I[🪝 before-session-kill]
    H --> I
    I --> J[Remove worktree --force<br/><i>session still alive, --force needed</i>]
    J --> K[🪝 after-worktree-remove]

    K --> L{deleteBranch?}
    L -- yes --> M[🪝 before-branch-delete]
    M --> N[Delete branch<br/><i>CWD valid, worktree gone</i>]
    N --> O[✅ Print result<br/><i>terminal alive</i>]
    L -- no --> O

    O --> P[Switch away from session]
    P --> Q[Kill tmux session<br/><i>last thing — all output done</i>]
    Q --> R((Done<br/><i>user saw everything</i>))

    style J fill:#d4edda
    style N fill:#d4edda
    style O fill:#d4edda
    style G fill:#d4edda
    style I fill:#fff3cd
    style K fill:#fff3cd
    style M fill:#fff3cd
    style R fill:#cce5ff
```

## Legend

```mermaid
flowchart LR
    A[🪝 Hook] --> B[Green = safe/working]
    B --> C[Yellow = hook/decision]
    C --> D[Red = broken/invisible]
    D --> E[Blue = user-facing result]

    style A fill:#fff3cd
    style B fill:#d4edda
    style C fill:#fff3cd
    style D fill:#f8d7da
    style E fill:#cce5ff
```
