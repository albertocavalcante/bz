package config

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/albertocavalcante/bz/internal/config/modules"
	bzstarlark "github.com/albertocavalcante/bz/internal/starlark"
)

const docsDir = "../../docs/src/content/docs"

// docSnippets returns the ```starlark blocks of the user documentation.
func docSnippets(t testing.TB) []string {
	t.Helper()
	var snippets []string
	err := filepath.WalkDir(docsDir, func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || !strings.HasSuffix(path, ".mdx") {
			return err
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		block := make([]string, 0, 16)
		in := false
		for _, line := range strings.Split(string(data), "\n") {
			switch {
			case strings.HasPrefix(line, "```starlark"):
				in, block = true, block[:0]
			case in && strings.HasPrefix(line, "```"):
				in = false
				snippets = append(snippets, strings.Join(block, "\n")+"\n")
			case in:
				block = append(block, line)
			}
		}
		return nil
	})
	if err != nil {
		t.Fatalf("reading documentation examples: %v", err)
	}
	return snippets
}

func TestDocSnippetsFound(t *testing.T) {
	t.Parallel()
	if n := len(docSnippets(t)); n < 20 {
		t.Fatalf("found %d documentation snippets, want at least 20", n)
	}
}

func FuzzConfigSource(f *testing.F) {
	for _, snippet := range docSnippets(f) {
		f.Add(snippet)
	}
	f.Add("while True:\n    pass\n")
	f.Add("x = []\nx.append(x)\nsync.workflow(name = \"a\", origin = x, destination = x, modules = x)\n")

	f.Fuzz(func(t *testing.T, src string) {
		interp := NewLoader().createInterpreter(false)
		modules.SetWorkflowRegistry(interp.Thread())

		path := filepath.Join(t.TempDir(), "bz.star")
		if err := os.WriteFile(path, []byte(src), 0o644); err != nil {
			t.Fatal(err)
		}
		_, err := interp.ExecFile(path)
		if err == nil {
			return
		}
		var se *bzstarlark.Error
		if !errors.As(err, &se) || se.Pos.Line == 0 {
			t.Fatalf("error without a source position: %v", err)
		}
	})
}
