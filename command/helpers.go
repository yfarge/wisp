// command/helpers.go
package command

import (
	"fmt"
	"os"
)

func fatal(format string, args ...any) {
	fmt.Fprintf(os.Stderr, "ws: "+format+"\n", args...)
	os.Exit(1)
}
