// Command deplint checks which wisp package may import which, against the
// .deplint.rules.yml files. Each package's rules file lists the packages it may import.
// Only test files may import lib/testkit, whatever the rules allow. Only
// wispd imports domains, but for two packages an app's rules may allow:
// domain-agent/caller and domain-platform-policy/check, its local check.
package main

import (
	"fmt"
	"os"
)

func main() {
	if len(os.Args) != 2 {
		usage()
	}
	var err error
	switch os.Args[1] {
	case "lint":
		var n int
		n, err = runLint(".")
		if err == nil && n > 0 {
			os.Exit(1)
		}
	case "diagram":
		err = runDiagram(".")
	default:
		usage()
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "deplint:", err)
		os.Exit(2)
	}
}

func usage() {
	fmt.Fprintln(os.Stderr, "usage: deplint lint|diagram")
	os.Exit(2)
}

// runLint prints one line per violation and returns how many there were.
func runLint(dir string) (int, error) {
	root, domains, err := loadAllRules(dir)
	if err != nil {
		return 0, err
	}
	pkgs, err := loadPackages()
	if err != nil {
		return 0, err
	}
	vs := Lint(root, domains, pkgs)
	for _, v := range vs {
		if v.To == "" {
			fmt.Printf("%s: %s\n", v.From, v.Reason)
		} else {
			fmt.Printf("%s imports %s: %s\n", v.From, v.To, v.Reason)
		}
	}
	return len(vs), nil
}
