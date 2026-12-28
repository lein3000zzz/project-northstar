// Command northstar starts projects in a chosen architecture.
package main

import (
	"os"

	"github.com/lein3000zzz/project-northstar/internal/cli"
)

func main() {
	os.Exit(cli.Run(os.Args[1:], os.Stdout, os.Stderr))
}
