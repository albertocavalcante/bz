package modules

import (
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	bzstarlark "github.com/albertocavalcante/bz/internal/starlark"
)

const docsDir = "../../../docs/src/content/docs"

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
		opts := make([]bzstarlark.Option, 1, 1+len(All()))
		opts[0] = bzstarlark.WithMaxSteps(100_000)
		for name, module := range All() {
			opts = append(opts, bzstarlark.WithModule(name, module))
		}
		interp := bzstarlark.New(opts...)
		SetWorkflowRegistry(interp.Thread())
		SetConfigDefaults(interp.Thread())

		_, err := interp.ExecSource("/cfg/bz.star", []byte(src))
		if err != nil && bzstarlark.FormatError(err) == "" {
			t.Fatalf("error with empty message for %q", src)
		}
	})
}
