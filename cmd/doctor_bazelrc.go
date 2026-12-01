package cmd

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/albertocavalcante/bz/internal/bzconfig"
	"github.com/albertocavalcante/bz/internal/display"
)

// bzlmodSetting is what the workspace .bazelrc says about --enable_bzlmod for
// the build command.
type bzlmodSetting struct {
	set       bool
	enabled   bool
	where     string // file:line of the deciding option
	uncertain string // file:line of an option bz cannot evaluate that could change it
}

type rcOption struct {
	command, word, where string
}

// readBzlmodSetting evaluates --enable_bzlmod from root/.bazelrc and the files
// it imports. Bazel applies "always" options, then "common", then "build"
// (BlazeOptionHandler.getCommandNamesToParse), so later groups win. Lines
// scoped to a config ("build:ci") or another command do not change the
// default and are ignored; a --config in an applied line expands such lines,
// which bz does not do, so it makes the result uncertain.
func readBzlmodSetting(root string) (bzlmodSetting, error) {
	var s bzlmodSetting
	root, err := filepath.Abs(root)
	if err != nil {
		return s, err
	}
	var opts []rcOption
	if err := readRcFile(root, filepath.Join(root, ".bazelrc"), true, map[string]bool{}, &opts, &s.uncertain); err != nil {
		return s, err
	}
	for _, command := range []string{"always", "common", "build"} {
		for _, o := range opts {
			if o.command != command {
				continue
			}
			if strings.HasPrefix(o.word, "--config") && s.uncertain == "" {
				s.uncertain = o.where
			}
			enabled, ok, err := parseBzlmodFlag(o.word)
			if err != nil {
				return s, fmt.Errorf("%s: %w", o.where, err)
			}
			if ok {
				s.set, s.enabled, s.where = true, enabled, o.where
			}
		}
	}
	return s, nil
}

// readRcFile appends the options of one rc file, following imports in place
// as Bazel's client does (src/main/cpp/rc_file.cc, RcFile::ParseFile). A
// missing file is an error unless optional.
func readRcFile(root, path string, optional bool, stack map[string]bool, opts *[]rcOption, uncertain *string) error {
	name := rcDisplayName(root, path)
	data, err := os.ReadFile(path)
	if optional && errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		var pathErr *fs.PathError
		if errors.As(err, &pathErr) {
			err = pathErr.Err
		}
		return fmt.Errorf("cannot read %s: %w", name, err)
	}
	stack[path] = true
	defer delete(stack, path)

	// A backslash at the end of a line continues it; locations name the first line.
	var pending strings.Builder
	start := 0
	for i, line := range strings.Split(string(data), "\n") {
		if pending.Len() == 0 {
			start = i + 1
		}
		line = strings.TrimSuffix(line, "\r")
		if cut, ok := strings.CutSuffix(line, `\`); ok {
			pending.WriteString(cut)
			continue
		}
		pending.WriteString(line)
		words := rcWords(pending.String())
		pending.Reset()
		if len(words) == 0 {
			continue
		}
		where := fmt.Sprintf("%s:%d", name, start)
		switch words[0] {
		case "import", "try-import":
			if len(words) != 2 {
				return fmt.Errorf("%s: invalid %s declaration", where, words[0])
			}
			target := rcImportPath(root, words[1])
			if stack[target] {
				return fmt.Errorf("%s: import cycle through %s", where, rcDisplayName(root, target))
			}
			if err := readRcFile(root, target, words[0] == "try-import", stack, opts, uncertain); err != nil {
				return err
			}
		case "try-import-if-bazel-version":
			// bz does not evaluate the version condition; an existing target
			// makes the result uncertain.
			if len(words) == 3 && *uncertain == "" {
				if _, err := os.Stat(rcImportPath(root, words[2])); err == nil {
					*uncertain = where
				}
			}
		default:
			for _, word := range words[1:] {
				*opts = append(*opts, rcOption{command: words[0], word: word, where: where})
			}
		}
	}
	return nil
}

// rcWords splits a line into words like Bazel's client does
// (src/main/cpp/util/strings.cc, Tokenize): whitespace separates words,
// quotes group them, a backslash escapes the next character, and "#" outside
// quotes starts a comment.
func rcWords(line string) []string {
	var words []string
	var word strings.Builder
	var quote byte
	flush := func() {
		if word.Len() > 0 {
			words = append(words, word.String())
			word.Reset()
		}
	}
	for i := 0; i < len(line); i++ {
		c := line[i]
		switch {
		case c == '\\':
			if i+1 < len(line) {
				i++
				word.WriteByte(line[i])
			}
		case quote != 0:
			if c == quote {
				quote = 0
			} else {
				word.WriteByte(c)
			}
		case c == '#':
			flush()
			return words
		case c == '\'' || c == '"':
			quote = c
		case c == ' ' || c == '\t' || c == '\r' || c == '\n':
			flush()
		default:
			word.WriteByte(c)
		}
	}
	flush()
	return words
}

// parseBzlmodFlag reports whether word sets --enable_bzlmod, and to what.
// Values follow Bazel's BooleanConverter (common/options/Converters.java).
func parseBzlmodFlag(word string) (enabled, ok bool, err error) {
	switch word {
	case "--enable_bzlmod":
		return true, true, nil
	case "--noenable_bzlmod":
		return false, true, nil
	}
	value, found := strings.CutPrefix(word, "--enable_bzlmod=")
	if !found {
		return false, false, nil
	}
	switch strings.ToLower(value) {
	case "true", "1", "yes", "t", "y":
		return true, true, nil
	case "false", "0", "no", "f", "n":
		return false, true, nil
	}
	return false, false, fmt.Errorf("--enable_bzlmod=%s is not a boolean", display.Escape(value))
}

// rcImportPath resolves an import target to an absolute path. %workspace%
// means the workspace root; other paths are relative to the current
// directory, as in Bazel.
func rcImportPath(root, target string) string {
	if rest, ok := strings.CutPrefix(target, "%workspace%"); ok {
		return filepath.Join(root, rest)
	}
	if abs, err := filepath.Abs(target); err == nil {
		return abs
	}
	return target
}

// rcDisplayName names an rc file relative to the workspace root when it is
// inside it.
func rcDisplayName(root, path string) string {
	if rel, err := filepath.Rel(root, path); err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return bzconfig.DisplayPath(filepath.ToSlash(rel))
	}
	return bzconfig.DisplayPath(path)
}
