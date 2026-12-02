package mod

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestEmptyWorkspace_JSONAndText(t *testing.T) {
	tests := []struct {
		name     string
		args     []string
		wantJSON string
		wantText string
	}{
		{
			name:     "outdated",
			args:     []string{"outdated"},
			wantJSON: `{"total":0,"outdated":0,"failed":0,"dependencies":[]}`,
			wantText: "No dependencies found in MODULE.bazel\n",
		},
		{
			name:     "licenses",
			args:     []string{"licenses"},
			wantJSON: `{"modules":[],"summary":{},"unchecked":0,"overridden":0}`,
			wantText: "No dependencies found.\n",
		},
	}

	for _, tt := range tests {
		for _, asJSON := range []bool{true, false} {
			mode := "text"
			if asJSON {
				mode = "json"
			}
			t.Run(tt.name+"/"+mode, func(t *testing.T) {
				dir := t.TempDir()
				require.NoError(t, os.WriteFile(filepath.Join(dir, "MODULE.bazel"),
					[]byte("module(name = \"demo\", version = \"1.0.0\")\n"), 0o644))
				t.Chdir(dir)

				args := append([]string{}, tt.args...)
				if asJSON {
					args = append(args, "--format=json")
				}
				t.Cleanup(func() { outdatedFormat, licensesFormat = "text", "text" })

				var stdout bytes.Buffer
				Cmd.SetOut(&stdout)
				Cmd.SetErr(&bytes.Buffer{})
				Cmd.SetArgs(args)
				t.Cleanup(func() { Cmd.SetOut(os.Stdout); Cmd.SetErr(os.Stderr); Cmd.SetArgs(nil) })

				require.NoError(t, Cmd.Execute())
				if asJSON {
					assert.JSONEq(t, tt.wantJSON, stdout.String())
				} else {
					assert.Equal(t, tt.wantText, stdout.String())
				}
			})
		}
	}
}
