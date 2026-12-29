// Command nelan-mcp exposes the desktop's explicitly authorized evidence on
// stdio. It never opens a configuration file or starts a listener.
package main

import (
	"fmt"
	"os"

	"nelan/internal/assist"
)

func main() {
	if len(os.Args) != 1 {
		fmt.Fprintln(os.Stderr, "nelan-mcp accepts no command-line arguments")
		os.Exit(2)
	}
	key := os.Getenv(assist.SessionEnv)
	os.Unsetenv(assist.SessionEnv)
	if err := assist.Serve(os.Stdin, os.Stdout, key); err != nil {
		fmt.Fprintln(os.Stderr, "nelan-mcp: stdio session closed")
		os.Exit(1)
	}
}
