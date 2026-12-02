package cache

import (
	"os"
	"testing"

	"github.com/albertocavalcante/bz/internal/bzconfig"
	"github.com/albertocavalcante/bz/internal/cli"
	"github.com/albertocavalcante/bz/internal/testenv"
	"github.com/albertocavalcante/bz/internal/testutil"
)

func TestMain(m *testing.M) {
	Configure()
	os.Exit(testenv.Run(m, testutil.IsolatedConfig))
}

// setCacheDir points the cache commands at dir through BZ_CACHE_DIR, as a
// user would; the commands have no flag for it.
func setCacheDir(t *testing.T, dir string) {
	t.Helper()
	t.Setenv(bzconfig.EnvCacheDir, dir)
	cli.ResetCachedConfig()
	t.Cleanup(cli.ResetCachedConfig)
}
