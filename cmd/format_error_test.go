package cmd

import (
	"bytes"
	"errors"
	"fmt"
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/albertocavalcante/bz/internal/bzconfig"
	registrylib "github.com/albertocavalcante/bz/internal/registry"
)

func TestPrintError_Lists(t *testing.T) {
	a, b := errors.New("first"), errors.New("second\nline")
	for _, tc := range []struct {
		name string
		err  error
		want string
	}{
		{"single", a, "Error: first\n"},
		{"problems", bzconfig.Problems{a, b}, "Error: 2 problems:\n  - first\n  - second\n    line\n"},
		{"wrapped problems", fmt.Errorf("loading config: %w", bzconfig.Problems{a, b}), "Error: loading config: 2 problems:\n  - first\n  - second\n    line\n"},
		{"twice wrapped problems", fmt.Errorf("x: %w", fmt.Errorf("y: %w", bzconfig.Problems{a, b})), "Error: x: y: 2 problems:\n  - first\n  - second\n    line\n"},
		{"one problem", bzconfig.Problems{a}, "Error: first\n"},
		{"text after the list", fmt.Errorf("%w (while loading)", bzconfig.Problems{a, b}), "Error: first\nsecond\nline (while loading)\n"},
		{"several %w", fmt.Errorf("%w (%w)", a, b), "Error: first (second\nline)\n"},
		{
			"offline error says it once, then the registry and the help",
			fmt.Errorf("search failed: %w", registrylib.NewOfflineListingError("https://example.com/reg")),
			"Error: search failed: You are in offline mode and listing a registry's modules needs the network.\n" +
				"  registry: https://example.com/reg\n" +
				"  help: search a local registry:\n" +
				"        bz --registry=/path/to/registry mod search <query>\n" +
				"  help: rerun with --offline=false to allow the network\n",
		},
		{
			"offline error with text after it keeps that text",
			fmt.Errorf("%w (see docs)", registrylib.NewOfflineCacheMissError("rules_go", "https://example.com/reg")),
			"Error: You are in offline mode but 'rules_go' is not cached. (see docs)\n" +
				"  registry: https://example.com/reg\n" +
				"  help: cache the module first (on a connected machine):\n" +
				"        bz cache download rules_go\n" +
				"  help: use a local registry:\n" +
				"        bz --registry=file:///path/to/registry mod info rules_go\n" +
				"  help: allow the network for this run:\n" +
				"        bz --offline=false mod info rules_go\n",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var out bytes.Buffer
			printError(&out, tc.err)
			assert.Equal(t, tc.want, out.String())
		})
	}
}
