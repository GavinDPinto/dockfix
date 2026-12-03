// Command dockfix analyzes Dockerfiles for size, security and build-speed
// problems and can automatically fix many of them.
package main

import (
	"os"

	"github.com/GavinDPinto/dockfix/internal/cli"
)

// Set by GoReleaser / the Makefile via -ldflags "-X main.version=...".
var version = "dev"

func main() {
	os.Exit(cli.Execute(version))
}
