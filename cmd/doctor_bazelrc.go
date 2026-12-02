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

// maxRcItems bounds the options doctor reads from rc files and the options
// config expansion produces, and maxRcImports the imports. Files or configs
// that each pull in the next one twice double the work per line; Bazel has
// the same blowup, but doctor must stop.
const (
	maxRcItems   = 100_000
	maxRcImports = 10_000
)

// bzlmodSetting is what the workspace .bazelrc says about --enable_bzlmod for
// the build command.
type bzlmodSetting struct {
	set       bool
	enabled   bool
	where     string // file:line of the deciding option, and the --config that pulled it in
	uncertain string // why the result may differ, when bz cannot tell
}

type rcOption struct {
	command, word, where string
	via                  string // the applied option whose expansion produced this one
}

// The rc evaluation below follows Bazel 9.0.0. rc_file.cc (RcFile::ParseFile)
// reads files and imports; BlazeOptionHandler.getCommandNamesToParse orders
// options as always, common, build; ConfigExpander expands --config, and
// --enable_platform_specific_config, in place.
var rcCommands = []string{"always", "common", "build"}

// readBzlmodSetting evaluates --enable_bzlmod from root/.bazelrc and its
// imports. platform names the host's config for
// --enable_platform_specific_config, such as "linux" or "macos".
func readBzlmodSetting(root, platform string) (bzlmodSetting, error) {
	root, err := filepath.Abs(root)
	if err != nil {
		return bzlmodSetting{}, err
	}
	r := rcReader{root: root, stack: map[string]bool{}, defined: map[string]bool{}}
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
	return r.evaluate(platform)
}

type rcReader struct {
	root      string
	stack     map[string]bool // files being read, to detect import cycles
	opts      []rcOption
	defined   map[string]bool // commands with options, such as "build:ci"
	items     int             // options read, bounded by maxRcItems
	imports   int             // imports followed, bounded by maxRcImports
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
			r.defined[words[0]] = true
			r.items += len(words) - 1
			if r.items > maxRcItems {
				return fmt.Errorf("%s: the rc files hold more than %d options", where, maxRcItems)
			}
			for i := 1; i < len(words); i++ {
				word := words[i]
				// Bazel accepts "--config name" only outside config definitions
				// (ConfigExpander.getExpansion).
				if word == "--config" && i+1 < len(words) && !strings.Contains(words[0], ":") {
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
// builds, with configs expanded in place.
func (r *rcReader) evaluate(platform string) (bzlmodSetting, error) {
	seq, undefined, err := r.flatten(-1, "")
	if err != nil {
		return bzlmodSetting{}, err
	}
	// --enable_platform_specific_config expands the host's config right after
	// the option that last set it, when that config exists.
	platformAt, platformOn := -1, false
	for i, o := range seq {
		on, ok, err := parseBoolFlag(o.word, "enable_platform_specific_config")
		if err != nil {
			return bzlmodSetting{}, fmt.Errorf("%s: %w", o.where, err)
		}
		if ok {
			platformAt, platformOn = i, on
		}
	}
	if platformOn && r.hasConfig(platform) {
		if seq, undefined, err = r.flatten(platformAt, platform); err != nil {
			return bzlmodSetting{}, err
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
			if o.via != "" {
				s.where += " (through " + o.via + ")"
			}
		}
	}
	// A config defined elsewhere, such as a user rc file, can change the
	// result only when it comes after the deciding option.
	if platformOn && !r.hasConfig(platform) && platformAt > decided && s.uncertain == "" {
		s.uncertain = seq[platformAt].where + " sets --enable_platform_specific_config, and the workspace .bazelrc does not define config " + display.Escape(platform)
	}
	for i, o := range seq {
		if name, ok := undefined[i]; ok && i > decided && s.uncertain == "" {
			s.uncertain = o.where + " uses --config=" + display.Escape(name) + ", which the workspace .bazelrc does not define"
		}
	}
	return s, nil
}

// flatten lists the options that apply to builds in order: always, common,
// then build, each --config replaced in place by the options of always:name,
// common:name and build:name (ConfigExpander.getExpansion), and the platform
// config expanded after the option at index platformAt. It also returns the
// positions of configs the workspace rc files do not define.
func (r *rcReader) flatten(platformAt int, platform string) ([]rcOption, map[int]string, error) {
	var seq []rcOption
	undefined := map[int]string{}
	byCommand := map[string][]rcOption{}
	for _, o := range r.opts {
		byCommand[o.command] = append(byCommand[o.command], o)
	}
	var emit func(o rcOption, chain []string, via string) error
	expand := func(name string, chain []string, via string) error {
		for _, command := range rcCommands {
			for _, o := range byCommand[command+":"+name] {
				if err := emit(o, chain, via); err != nil {
					return err
				}
			}
		}
		return nil
	}
	emit = func(o rcOption, chain []string, via string) error {
		if len(seq) >= maxRcItems {
			if via == "" {
				via = o.where
			}
			return fmt.Errorf("%s expands to more than %d options", via, maxRcItems)
		}
		o.via = via
		seq = append(seq, o)
		if len(seq)-1 == platformAt {
			if err := expand(platform, []string{platform}, "--enable_platform_specific_config at "+o.where); err != nil {
				return err
			}
		}
		var name string
		switch {
		case len(chain) > 0 && strings.HasPrefix(o.word, "--config"):
			// Inside a definition Bazel takes any word that starts with
			// --config as a config and its value after "="
			// (ConfigExpander.getExpansion).
			i := strings.Index(o.word, "=")
			if i < 0 {
				return fmt.Errorf("%s: config %s uses %s without =value, which Bazel rejects in a config definition; write --config=<name>", o.where, display.Escape(chain[len(chain)-1]), display.Escape(o.word))
			}
			name = o.word[i+1:]
		case strings.HasPrefix(o.word, "--config="):
			name = strings.TrimPrefix(o.word, "--config=")
		case o.word == "--config":
			return fmt.Errorf("%s: --config needs a value", o.where)
		default:
			return nil // another option, such as --configure
		}
		for _, c := range chain {
			if c == name {
				return fmt.Errorf("%s: --config=%s expands to itself (%s -> %s)", o.where, display.Escape(name), display.Escape(strings.Join(chain, " -> ")), display.Escape(name))
			}
		}
		if !r.hasConfig(name) {
			undefined[len(seq)-1] = name
			return nil
		}
		if via == "" {
			via = display.Escape(o.word) + " at " + o.where
		}
		return expand(name, append(chain[:len(chain):len(chain)], name), via)
	}
	for _, command := range rcCommands {
		for _, o := range byCommand[command] {
			if err := emit(o, nil, ""); err != nil {
				return nil, nil, err
			}
		}
	}
	return seq, undefined, nil
}

func (r *rcReader) hasConfig(name string) bool {
	for _, command := range rcCommands {
		if r.defined[command+":"+name] {
			return true
		}
	}
	return false
}

// hostPlatform names the config --enable_platform_specific_config selects
// on an OS named as in runtime.GOOS (ConfigExpander.getPlatformName).
func hostPlatform(goos string) string {
	if goos == "darwin" {
		return "macos"
	}
	return goos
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
