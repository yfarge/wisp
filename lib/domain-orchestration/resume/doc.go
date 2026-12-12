// Package resume will own the workflow behind wisp resume. It has none
// until stage 7b (Decision 17): a resume only goes forward, and running
// it again picks up where it stopped. It starts agents, which 7b changes.
// Until then wisp's command does it, after it meets the task's
// unfinished run as every workflow command does, and shares its steps
// with the workflows' Steps.
package resume
