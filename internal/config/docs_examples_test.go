package config

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/albertocavalcante/bz/internal/starlark/builtins"
)

// Every ```starlark block in the docs and README is executed with the
// production config loader. A block that is intentionally not a runnable
// bz.star (placeholders such as "...", MODULE.bazel content, wrong-usage
// examples) says so in its fence: ```starlark partial. Blocks may use the
// names bcr, mirror and modules without defining them; the docs introduce
// them in the first examples and the test supplies them when a block does
// not assign them itself.
var fenceOpen = regexp.MustCompile("^\\s*```starlark(\\s+(\\S+))?\\s*$")

// Variables a snippet reads with env("NAME") or auth.bearer_token(env = "NAME")
// are set and allowed so it runs.
var envCall = regexp.MustCompile(`env(?:\(| =) ?"([A-Za-z0-9_]+)"`)

type docSnippet struct {
	file    string
	line    int
	partial bool
	indent  string
	code    string
}

var docsPrelude = []struct{ name, def string }{
	{"bcr", `registry.http("https://bcr.bazel.build")`},
	{"mirror", `registry.http("https://bcr-mirror.internal")`},
	{"modules", `["rules_go"]`},
}

func withPrelude(code string) string {
	var pre string
	for _, p := range docsPrelude {
		if !regexp.MustCompile(`(?m)^` + p.name + `\s*=`).MatchString(code) {
			pre += p.name + " = " + p.def + "\n"
		}
	}
	return pre + code
}

func TestDocsConfigExamples(t *testing.T) {
	root := filepath.Join("..", "..")
	var files []string
	err := filepath.WalkDir(filepath.Join(root, "docs", "src", "content", "docs"), func(p string, d os.DirEntry, err error) error {
		if err == nil && !d.IsDir() && (strings.HasSuffix(p, ".md") || strings.HasSuffix(p, ".mdx")) {
			files = append(files, p)
		}
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	files = append(files, filepath.Join(root, "README.md"))

	ran := 0
	for _, file := range files {
		data, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		rel, _ := filepath.Rel(root, file)
		for _, s := range extractSnippets(filepath.ToSlash(rel), string(data)) {
			if s.partial {
				continue
			}
			ran++
			t.Run(fmt.Sprintf("%s:%d", s.file, s.line), func(t *testing.T) {
				var allowed []string
				for _, m := range envCall.FindAllStringSubmatch(s.code, -1) {
					t.Setenv(m[1], "docs-example")
					allowed = append(allowed, m[1])
				}
				dir := t.TempDir()
				if err := os.WriteFile(filepath.Join(dir, "bz.star"), []byte(withPrelude(s.code)), 0o644); err != nil {
					t.Fatal(err)
				}
				if _, err := (&Loader{workingDir: dir, env: builtins.EnvPolicy{Allowed: allowed}}).Load("bz.star"); err != nil {
					t.Fatalf("%v\n%s", err, s.code)
				}
			})
		}
	}
	if ran == 0 {
		t.Fatal("no starlark snippets found; the docs path or fence syntax changed")
	}
}

func extractSnippets(file, text string) []docSnippet {
	var out []docSnippet
	var cur *docSnippet
	for i, line := range strings.Split(text, "\n") {
		switch {
		case cur == nil:
			if m := fenceOpen.FindStringSubmatch(line); m != nil {
				cur = &docSnippet{file: file, line: i + 1, partial: m[2] == "partial", indent: line[:len(line)-len(strings.TrimLeft(line, " \t"))]}
			}
		case strings.TrimSpace(line) == "```":
			out = append(out, *cur)
			cur = nil
		default:
			cur.code += strings.TrimPrefix(line, cur.indent) + "\n"
		}
	}
	return out
}
