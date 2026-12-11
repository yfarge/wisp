// Package ports owns each task's port block: the number a task is given at
// its first setup, which is its WISP_NUMBER. A task whose setup never ran
// has none. The task's id is stored without being interpreted.
//
// Take gives a task its number, and says whether it gave it now. Number
// reads one task's number and Numbers every task's. Block is the
// rule for a number's ports, 20000 + 10 × number and the 9 after it, which
// wisp info shows and wisp remove stops listeners on.
package ports
