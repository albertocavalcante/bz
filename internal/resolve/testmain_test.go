package resolve

import (
	"os"
	"testing"

	"github.com/albertocavalcante/bz/internal/bzconfig"
	"github.com/albertocavalcante/bz/internal/cli"
	"github.com/albertocavalcante/bz/internal/testenv"
)

// TestMain keeps the machine's own bz configuration, such as
// /etc/bz/config.toml, out of the tests.
func TestMain(m *testing.M) {
	os.Exit(testenv.Run(m, func(home string) func() {
		return cli.SetEnvironment(bzconfig.OSEnvironment().Isolated(home))
	}))
}
