package cmd

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/albertocavalcante/bz/internal/bzconfig"
	"github.com/albertocavalcante/bz/internal/display"
)

// maxRcBytes bounds each rc file doctor reads; an import of /dev/zero or a
// huge file must not hang or exhaust memory.
const maxRcBytes = 1 << 20

// maxRcItems bounds the options doctor reads from rc files, and maxRcImports
// the imports. Files that each import the next one twice double the work per
// file; Bazel has the same blowup, but doctor must stop.
const (
	maxRcItems   = 100_000
	maxRcImports = 10_000
)

// bzlmodSetting is what the workspace .bazelrc says about --enable_bzlmod for
// the build command.
type bzlmodSetting struct {
	set       bool
	enabled   bool
	where     string // file:line of the deciding option
	uncertain string // why the result may differ, when bz cannot tell
}

type rcOption struct {
	command, word, where string
}

// The rc evaluation below follows Bazel 9.0.0: rc_file.cc (RcFile::ParseFile)
// reads files and imports, and BlazeOptionHandler.getCommandNamesToParse
// orders options as always, common, build.
var rcCommands = []string{"always", "common", "build"}

// readBzlmodSetting evaluates --enable_bzlmod from root/.bazelrc and its
// imports.
func readBzlmodSetting(root string) (bzlmodSetting, error) {
	root, err := filepath.Abs(root)
	if err != nil {
		return bzlmodSetting{}, err
	}
	r := rcReader{root: root, stack: map[string]bool{}}
	data, err := readRcBytes(filepath.Join(root, ".bazelrc"))
	if errors.Is(err, os.ErrNotExist) {
		return bzlmodSetting{}, nil
	}
	if err != nil {
		return bzlmodSetting{}, fmt.Errorf("cannot read .bazelrc: %w", err)
	}
	if err := r.parse(filepath.Join(root, ".bazelrc"), data); err != nil {
		return bzlmodSetting{}, err
	}
	return r.evaluate()
}

type rcReader struct {
	root      string
	stack     map[string]bool // files being read, to detect import cycles
	opts      []rcOption
	items     int // options read, bounded by maxRcItems
	imports   int // imports followed, bounded by maxRcImports
	uncertain string
}

// parse appends the options of one rc file, following imports in place.
func (r *rcReader) parse(path string, data []byte) error {
	name := rcDisplayName(r.root, path)
	r.stack[path] = true
	defer delete(r.stack, path)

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
				return fmt.Errorf("%s: invalid import declaration", where)
			}
			if err := r.include(where, rcImportPath(r.root, words[1]), words[0] == "try-import"); err != nil {
				return err
			}
		case "try-import-if-bazel-version":
			// bz does not evaluate the version condition; a readable target
			// makes the result uncertain.
			if len(words) != 3 {
				return fmt.Errorf("%s: invalid import declaration", where)
			}
			if _, err := readRcBytes(rcImportPath(r.root, words[2])); err == nil && r.uncertain == "" {
				r.uncertain = where + " imports a file only for some Bazel versions, which bz does not evaluate"
			}
		default:
			r.items += len(words) - 1
			if r.items > maxRcItems {
				return fmt.Errorf("%s: the rc files hold more than %d options", where, maxRcItems)
			}
			for i := 1; i < len(words); i++ {
				word := words[i]
				if word == "--config" && i+1 < len(words) {
					i++
					word = "--config=" + words[i]
				}
				r.opts = append(r.opts, rcOption{command: words[0], word: word, where: where})
			}
		}
	}
	return nil
}

// include reads an imported file. A try-import of a file that cannot be read
// is skipped, as Bazel does.
func (r *rcReader) include(where, path string, optional bool) error {
	if r.stack[path] {
		return fmt.Errorf("%s: import cycle through %s", where, rcDisplayName(r.root, path))
	}
	r.imports++
	if r.imports > maxRcImports {
		return fmt.Errorf("%s: the rc files import more than %d files", where, maxRcImports)
	}
	data, err := readRcBytes(path)
	if err != nil {
		if optional {
			return nil
		}
		return fmt.Errorf("%s: cannot read %s: %w", where, rcDisplayName(r.root, path), err)
	}
	return r.parse(path, data)
}

// evaluate returns the last --enable_bzlmod among the options that apply to
// builds. bz does not expand configs, so a --config, or
// --enable_platform_specific_config, after the deciding option could change
// the result and makes it uncertain.
func (r *rcReader) evaluate() (bzlmodSetting, error) {
	var seq []rcOption
	for _, command := range rcCommands {
		for _, o := range r.opts {
			if o.command == command {
				seq = append(seq, o)
			}
		}
	}
	s := bzlmodSetting{uncertain: r.uncertain}
	decided := -1
	for i, o := range seq {
		enabled, ok, err := parseBoolFlag(o.word, "enable_bzlmod", "experimental_enable_bzlmod")
		if err != nil {
			return bzlmodSetting{}, fmt.Errorf("%s: %w", o.where, err)
		}
		if ok {
			s.set, s.enabled, s.where, decided = true, enabled, o.where, i
		}
	}
	for _, o := range seq[decided+1:] {
		if s.uncertain != "" {
			break
		}
		platform, _, err := parseBoolFlag(o.word, "enable_platform_specific_config")
		switch {
		case err != nil:
			return bzlmodSetting{}, fmt.Errorf("%s: %w", o.where, err)
		case strings.HasPrefix(o.word, "--config="):
			s.uncertain = o.where + " uses " + display.Escape(o.word) + ", which bz does not expand"
		case platform:
			s.uncertain = o.where + " sets --enable_platform_specific_config, which bz does not expand"
		}
	}
	return s, nil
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

// parseBoolFlag reports whether word sets one of the named boolean options,
// and to what. Values follow Bazel's BooleanConverter
// (common/options/Converters.java).
func parseBoolFlag(word string, names ...string) (value, ok bool, err error) {
	for _, name := range names {
		switch word {
		case "--" + name:
			return true, true, nil
		case "--no" + name:
			return false, true, nil
		}
		v, found := strings.CutPrefix(word, "--"+name+"=")
		if !found {
			continue
		}
		switch strings.ToLower(v) {
		case "true", "1", "yes", "t", "y":
			return true, true, nil
		case "false", "0", "no", "f", "n":
			return false, true, nil
		}
		return false, false, fmt.Errorf("--%s=%s is not a boolean", name, display.Escape(v))
	}
	return false, false, nil
}

// readRcBytes reads a regular file of at most maxRcBytes.
func readRcBytes(path string) ([]byte, error) {
	f, err := os.Open(path)
	if err != nil {
		var pathErr *os.PathError
		if errors.As(err, &pathErr) {
			err = pathErr.Err
		}
		return nil, err
	}
	defer f.Close()
	if info, err := f.Stat(); err != nil {
		return nil, err
	} else if !info.Mode().IsRegular() {
		return nil, errors.New("not a regular file")
	}
	data, err := io.ReadAll(io.LimitReader(f, maxRcBytes+1))
	if err != nil {
		return nil, err
	}
	if len(data) > maxRcBytes {
		return nil, fmt.Errorf("larger than %d bytes", maxRcBytes)
	}
	return data, nil
}

// rcImportPath resolves an import target to an absolute path. A target
// starting with "%workspace%/" is relative to the workspace root
// (workspace_layout.h, kWorkspacePrefix); other paths are relative to the
// current directory, as in Bazel.
func rcImportPath(root, target string) string {
	if rest, ok := strings.CutPrefix(target, "%workspace%/"); ok {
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
