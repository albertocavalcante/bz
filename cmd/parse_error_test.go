package cmd

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestModList_SyntaxErrorHasWhereWhatAndHelp(t *testing.T) {
	writeWorkspace(t, map[string]string{"MODULE.bazel": "module(name = \"app\")\nbazel_dep(name = \"a\"\n"})

	stdout, stderr, code := runCLI(t, "mod", "list")

	assert.Equal(t, 1, code)
	assert.Empty(t, stdout)
	assert.Equal(t, "Error: MODULE.bazel:4:1: syntax error\n"+
		"  help: a bracket or string is still open at the end of the file, or a ',' is missing: check the last statement\n", stderr)
}
