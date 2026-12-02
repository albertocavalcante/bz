package httpclient

import (
	"os"
	"testing"

	"github.com/albertocavalcante/bz/internal/testenv"
)

// TestMain keeps these tests off the internet and away from the developer's
// own configuration (see testenv.Run).
func TestMain(m *testing.M) {
	os.Exit(testenv.Run(m))
}
