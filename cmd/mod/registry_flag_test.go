package mod

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/albertocavalcante/bz/internal/cli"
	"github.com/albertocavalcante/bz/internal/testutil"
)

func TestModInfo_NormalizesRegistryFlagBeforeUse(t *testing.T) {
	registryDir := testutil.SetupTestRegistry(t, map[string]testutil.TestModule{
		"rules_go": {Versions: []string{"0.50.1"}},
	})
	server := httptest.NewServer(http.FileServer(http.Dir(registryDir)))
	t.Cleanup(server.Close)

	for _, registryURL := range []string{
		registryDir,
		"file://" + registryDir,
		server.URL,
	} {
		t.Run(registryURL, func(t *testing.T) {
			cli.ResetCachedConfig()
			t.Cleanup(cli.ResetCachedConfig)
			t.Chdir(t.TempDir())
			oldRegistry := cli.Global.Registry
			cli.Global.Registry = " \t" + registryURL + "\n"
			t.Cleanup(func() { cli.Global.Registry = oldRegistry })

			infoFormat = "json"
			t.Cleanup(func() { infoFormat = "text" })
			var out bytes.Buffer
			infoCmd.SetOut(&out)

			require.NoError(t, runInfo(infoCmd, []string{"rules_go"}))
			assert.Contains(t, out.String(), `"name"`)
			assert.Equal(t, " \t"+registryURL+"\n", cli.Global.Registry)
		})
	}
}
