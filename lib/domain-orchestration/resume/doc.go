// Package resume owns the resume workflow (Workflow), which wisp resume
// starts in wispd, and wisp resume --all once for each task it restores
// (Prepare plans each run, and meets the run that holds the task). Its
// steps are settings, its point of no return, so a resume only goes
// forward and a Ctrl-C finishes it; unarchive; rebuild, which builds a
// stopped task's session (Rebuild), from its snapshot when it has one,
// else from [[windows]] (session.Layout), and tags a running one; setup,
// which reruns a failed setup in its setup window, the resume's error
// (Result.Error) when it can't; and agents, which starts the agents the
// rebuild gives (agent.Starts), each resumed one watched by wispd, each
// line typed only into the pane the rebuild tagged. A rebuild cut short
// starts no agents when its run is resumed (rebuild). A completed run's
// result (Result) is what it did. Add, remove and migrate's steps call
// Rebuild when they bring a session back. Deps.Open opens windows with
// each agent window's command through its harness, then tags the
// session's panes (report.Register), which domain-session can't;
// RegisterPane registers one. Number and SessionEnv are a task's number
// and the environment its session carries. LinkSkills links a task's
// skills into its folder, for add, remove and wisp's commands that
// change a task's repos. GoneWorktrees names a task's worktrees whose
// folder is gone.
package resume
