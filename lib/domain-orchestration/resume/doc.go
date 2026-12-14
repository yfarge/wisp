// Package resume rebuilds a stopped task's session (Rebuild): from its
// snapshot when it has one, else from [[windows]] (session.Layout), with
// its failed setup run again in its setup window. It gives the agents to
// start, which agent.Starts starts. It has no workflow until stage 7b's
// resume moves to wispd (Decision 17): a resume only goes forward, and
// running it again picks up where it stopped. wisp's command calls
// Rebuild for wisp resume and restore, and add, remove and migrate's
// steps call it when they bring a session back. Deps.Open opens windows
// with each agent window's command through its harness, then tags the
// session's panes (report.Register), which domain-session can't;
// RegisterPane registers one. Number and SessionEnv are a task's number
// and the environment its session carries. LinkSkills links a task's
// skills into its folder, for add, remove and wisp's commands that
// change a task's repos.
package resume
