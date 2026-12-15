// Command avcs-dev is the internal developer utility. It is not shipped to users.
package main

import (
	"fmt"
	"io"
	"os"

	"avcs/pkg/brand"
)

func main() {
	os.Exit(run(os.Args[1:], os.Stdout, os.Stderr))
}

// run executes the command line and returns the process exit code.
func run(args []string, stdout, stderr io.Writer) int {
	if len(args) == 1 && (args[0] == "version" || args[0] == "--version") {
		if _, err := fmt.Fprintln(stdout, brand.VersionString(brand.DevName)); err != nil {
			return 1
		}
		return 0
	}
	// The usage text is best effort: there is nothing to do if stderr is closed.
	_, _ = fmt.Fprintf(stderr, "usage: %s version\n", brand.DevName)
	return 2
}
