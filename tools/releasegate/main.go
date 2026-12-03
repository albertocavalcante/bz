// Command releasegate checks release tags and archives and publishes releases.
package main

import (
	"context"
	"os"

	"github.com/albertocavalcante/bz/internal/releasegate"
)

func main() {
	os.Exit(releasegate.Main(context.Background(), os.Args[1:], os.Getenv, os.Stdout, os.Stderr))
}
