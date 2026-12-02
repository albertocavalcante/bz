package resolve

import (
	"testing"

	"github.com/stretchr/testify/assert"

	gobzlmod "github.com/albertocavalcante/go-bzlmod"

	"github.com/albertocavalcante/bz/internal/module"
)

// A registry URL in a resolution error is shown without its password, query
// and fragment, with the credentials masked and non-ASCII bytes
// percent-encoded.
func TestResolveError_ShowsTheRegistryThroughDisplayURL(t *testing.T) {
	const registryURL = "http://user:pw@example.com/rég?token=abc#frag"
	err := &gobzlmod.RegistryError{ModuleName: "lib", Version: "1.0", URL: registryURL + "/modules/lib/1.0/MODULE.bazel", StatusCode: 502}

	got := resolveError(err, &module.File{Path: "MODULE.bazel"}, registryURL, registryURL, "")

	assert.EqualError(t, got, `registry http://xxxxx@example.com/r%C3%A9g answered HTTP 502 for MODULE.bazel of module "lib@1.0"`+
		"\nhelp: check the registry URL and your access to it")
	assert.NotContains(t, got.Error(), "pw")
	assert.NotContains(t, got.Error(), "token")
}
