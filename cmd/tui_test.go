package cmd

import (
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestRunTUICommand_RunsInteractive(t *testing.T) {
	origRunTUI := runTUI
	t.Cleanup(func() { runTUI = origRunTUI })

	called := 0
	runTUI = func() error {
		called++
		return nil
	}

	assert.NoError(t, runTUICommand(tuiCmd, []string{}))
	assert.Equal(t, 1, called, "interactive runner should be called once")
}

func TestRunTUICommand_ErrorPropagation(t *testing.T) {
	origRunTUI := runTUI
	t.Cleanup(func() { runTUI = origRunTUI })

	interactiveErr := errors.New("interactive failure")
	runTUI = func() error { return interactiveErr }

	assert.ErrorIs(t, runTUICommand(tuiCmd, []string{}), interactiveErr)
}

func TestTUIHeadlessIsRemoved(t *testing.T) {
	_, stderr, code := runCLI(t, "tui", "--headless")

	assert.Equal(t, 1, code)
	assert.Equal(t, "Error: unknown flag: --headless\nhelp: use bz mod list (with --format=json for scripts)\nRun 'bz tui --help' for usage.\n", stderr)
}
