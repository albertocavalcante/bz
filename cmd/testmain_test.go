package cmd

import (
	"os"
	"testing"

	"github.com/albertocavalcante/bz/internal/testenv"
	"github.com/albertocavalcante/bz/internal/testutil"
)

func TestMain(m *testing.M) {
	Configure()
	// No test may run the real bazel or Bazelisk (which can download a
	// release); a test that needs one installs its own fake.
	commandRunner = &MockCommandRunner{NotFound: true}
	os.Exit(testenv.Run(m, testutil.IsolatedConfig))
}
