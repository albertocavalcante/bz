// Command dist builds and packages bz release archives.
package main

import (
	"context"
	"os"

	"github.com/albertocavalcante/bz/internal/dist"
)

func main() {
	os.Exit(dist.Main(context.Background(), os.Args[1:], os.Stdout, os.Stderr))
}
