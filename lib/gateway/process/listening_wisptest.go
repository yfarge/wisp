//go:build wisptest

package process

import "fmt"

// guardListening stops a test build of wisp, the one the tests run, from
// running lsof on a block a real task could hold: blocks start at 20000
// and numbers are taken lowest first, so any block under 50000 (number
// 3000) could be one. A test's task holds an off-range block instead,
// such as number 4400 (ports 64000–64009).
func guardListening(base int) {
	if base < 50000 {
		panic(fmt.Sprintf("wisptest: lsof on ports %d–%d, a block a real task could hold; give the test's task an off-range block", base, base+9))
	}
}
