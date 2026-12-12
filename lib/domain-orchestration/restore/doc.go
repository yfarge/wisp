// Package restore will own the workflow behind wisp resume --all, which
// rebuilds the sessions tmux lost. It has none until stage 7b (Decision
// 17): restore only goes forward, and running it again picks up where it
// stopped. It starts agents, which 7b changes, and in 7b it becomes what
// the daemon does at login. Until then wisp's command does it, and shares
// its steps with the workflows' Steps.
package restore
