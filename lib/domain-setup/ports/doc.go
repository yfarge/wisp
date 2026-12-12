// Package ports owns each task's port block: the number a task is given at
// its first setup, which is its WISP_NUMBER. A task whose setup never ran
// has none. The task's id is stored without being interpreted.
//
// Take gives a task its number, and says whether it gave it now. Number
// reads one task's number and Numbers every task's. Block is the
// rule for a number's ports, 20000 + 10 × number and the 9 after it, which
// wisp info shows and wisp remove stops listeners on.
//
// service.go holds the services wisp remove calls, each checking task/remove
// on the task as the caller ctx carries: FreeIn gives the task's block back
// in the caller's transaction, and StopListeners stops the processes
// listening in its block that run in the task's folders, and no others; a
// task with no number has no block to look in.
package ports
