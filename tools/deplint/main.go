// Command deplint checks which wisp package may import which, against the
// .deplint.rules.yml files. Each package's rules file lists the packages it may import.
package main

import (
	"fmt"
	"os"
)

func main() {
	if len(os.Args) != 2 || os.Args[1] != "lint" {
		fmt.Fprintln(os.Stderr, "usage: deplint lint")
		os.Exit(2)
	}
	n, err := runLint(".")
	if err != nil {
		fmt.Fprintln(os.Stderr, "deplint:", err)
		os.Exit(2)
	}
	if n > 0 {
		os.Exit(1)
	}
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
			fmt.Printf("%s: %s\n", v.From, v.Why)
		} else {
			fmt.Printf("%s imports %s: %s\n", v.From, v.To, v.Why)
		}
	}
	return len(vs), nil
}
