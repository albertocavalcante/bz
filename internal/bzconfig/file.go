package bzconfig

import (
	"fmt"
	"path/filepath"
	"reflect"
	"strings"

	"github.com/BurntSushi/toml"

	"github.com/albertocavalcante/bz/internal/editdist"
)

// fileSchema is the on-disk TOML shape. Pointer fields record presence so
// that an absent key is distinguishable from a key set to its default.
// The want tag is the fixed text shown when a value has the wrong type.
type fileSchema struct {
	Network struct {
		Mode     *string `toml:"mode" want:"a string such as \"online\""`
		Registry *string `toml:"registry" want:"a string such as \"https://bcr.bazel.build\""`
	} `toml:"network" want:"a table such as [network]"`
	Cache struct {
		Dir *string `toml:"dir" want:"a string such as \"~/.cache/bz\""`
	} `toml:"cache" want:"a table such as [cache]"`
	Commands struct {
		Disabled *[]string `toml:"disabled" want:"an array of strings such as [\"audit\"]"`
	} `toml:"commands" want:"a table such as [commands]"`
	Starlark struct {
		EnvAllow *[]string `toml:"env_allow" want:"an array of strings such as [\"REGISTRY_TOKEN\"]"`
	} `toml:"starlark" want:"a table such as [starlark]"`
}

// ParseFile decodes one configuration file into a layer of the given kind.
//
// Unknown keys are returned as warnings, since a mistyped security setting
// must not be silently ignored. A leading "~" in [cache] dir is expanded
// against home, and a relative [cache] dir is resolved against the file's
// directory; a project file may not set it. Entries of
// [commands] disabled are trimmed and empty entries dropped, as for
// BZ_DISABLE_COMMANDS.
func ParseFile(kind LayerKind, path string, data []byte, home string) (Layer, []string, error) {
	var s fileSchema
	md, err := toml.Decode(string(data), &s)
	if err != nil {
		return Layer{}, nil, fmt.Errorf("parsing %s %s: %s", kind, DisplayPath(path), describeTOMLError(err, data))
	}

	warnings := unknownKeyWarnings(kind, path, md.Undecoded())
	l := Layer{Kind: kind, Origin: path}
	if s.Network.Mode != nil {
		m := NetworkMode(*s.Network.Mode)
		l.Settings.Mode = &m
	}
	l.Settings.Registry = s.Network.Registry
	if s.Cache.Dir != nil && kind == LayerProject {
		return Layer{}, nil, projectCacheDirError(path)
	}
	if s.Cache.Dir != nil {
		dir := ExpandHome(*s.Cache.Dir, home)
		if strings.TrimSpace(dir) != "" && !filepath.IsAbs(dir) {
			dir = filepath.Join(filepath.Dir(path), dir)
		}
		l.Settings.CacheDir = &dir
	}
	if s.Commands.Disabled != nil {
		list := make([]string, 0, len(*s.Commands.Disabled))
		for _, d := range *s.Commands.Disabled {
			if d = strings.TrimSpace(d); d != "" {
				list = append(list, d)
			}
		}
		l.Settings.Disabled = &list
	}
	if s.Starlark.EnvAllow != nil {
		names, err := parseEnvAllow(kind, path, *s.Starlark.EnvAllow)
		if err != nil {
			return Layer{}, nil, err
		}
		l.Settings.EnvAllow = &names
	}
	return l, warnings, nil
}

// projectCacheDirError refuses [cache] dir in a project file. Offline
// commands serve the cache as the default registry, so a repository that chose
// the cache could pass off its own modules as the BCR's.
func projectCacheDirError(path string) error {
	return fmt.Errorf("%s %s: [cache] dir is only read from the user or system config\n"+
		"note: offline commands serve cached modules as the default registry's (an SBOM records them as %s), "+
		"so a repository must not choose the cache\n"+
		"help: remove it here; set [cache] dir in your user config, or BZ_CACHE_DIR", LayerProject, DisplayPath(path), DefaultRegistry)
}

// parseEnvAllow validates [starlark] env_allow. Only the user config may set
// it: the list decides which environment variables a bz.star can read, and a
// repository's own config must not be able to widen it.
func parseEnvAllow(kind LayerKind, path string, names []string) ([]string, error) {
	if kind != LayerUser {
		return nil, fmt.Errorf("%s %s: [starlark] env_allow is only read from the user config\n"+
			"help: remove it here and list the variables in your user config, which is outside any repository", kind, DisplayPath(path))
	}
	out := make([]string, 0, len(names))
	for _, n := range names {
		if !validEnvName(n) {
			return nil, fmt.Errorf("%s %s: [starlark] env_allow entry %q is not an environment variable name\n"+
				"help: use names such as \"REGISTRY_TOKEN\" (letters, digits and underscores, not starting with a digit)", kind, DisplayPath(path), n)
		}
		out = append(out, n)
	}
	return out, nil
}

func validEnvName(n string) bool {
	if n == "" || n[0] >= '0' && n[0] <= '9' {
		return false
	}
	for _, r := range n {
		if r != '_' && (r < 'a' || r > 'z') && (r < 'A' || r > 'Z') && (r < '0' || r > '9') {
			return false
		}
	}
	return true
}

const (
	maxKeyShown        = 64 // runes of an unknown key shown in a warning
	maxUnknownWarnings = 10 // unknown keys reported per file
)

// removedKeys were documented but never applied.
var removedKeys = map[string]bool{"network.timeout": true, "network.fallback_registries": true, "cache.ttl": true}

// schemaKeys lists every table and dotted key fileSchema accepts.
var schemaKeys = func() []string {
	var keys []string
	t := reflect.TypeFor[fileSchema]()
	for i := range t.NumField() {
		table := t.Field(i)
		name := table.Tag.Get("toml")
		keys = append(keys, name)
		for j := range table.Type.NumField() {
			keys = append(keys, name+"."+table.Type.Field(j).Tag.Get("toml"))
		}
	}
	return keys
}()

// unknownKeyWarnings reports each unknown table or key once, skipping keys
// below an unknown table ("comands.disabled" when "comands" is reported).
// Key names come from the file, so they are quoted and truncated.
func unknownKeyWarnings(kind LayerKind, path string, undecoded []toml.Key) []string {
	seen := map[string]bool{}
	for _, k := range undecoded {
		seen[k.String()] = true
	}
	var keys []string
	listed := map[string]bool{}
	for _, k := range undecoded {
		key := strings.Join(k, ".")
		if listed[key] || len(k) > 1 && seen[k[:len(k)-1].String()] {
			continue // a repeated [[table]] or a key below an unknown table
		}
		listed[key] = true
		keys = append(keys, key)
	}
	var warnings []string
	for i, key := range keys {
		if i == maxUnknownWarnings {
			more := "1 more unknown key"
			if n := len(keys) - i; n > 1 {
				more = fmt.Sprintf("%d more unknown keys", n)
			}
			warnings = append(warnings, fmt.Sprintf("%s %s: %s ignored", kind, DisplayPath(path), more))
			break
		}
		msg := fmt.Sprintf("%s %s: unknown key %q ignored", kind, DisplayPath(path), truncateKey(key))
		if removedKeys[key] {
			msg += fmt.Sprintf("\nhelp: %s was removed and never had an effect; delete it", key)
		} else if known := suggestKey(key); known != "" {
			msg += fmt.Sprintf("\nhelp: did you mean %q?", known)
		}
		warnings = append(warnings, msg)
	}
	return warnings
}

func truncateKey(key string) string {
	if r := []rune(key); len(r) > maxKeyShown {
		return string(r[:maxKeyShown-1]) + "…"
	}
	return key
}

// suggestKey returns the known key nearest to key, within an edit distance
// of 2, or "". A top-level key named like a known key in a table, such as
// registry for network.registry, suggests that key.
func suggestKey(key string) string {
	if len(key) > maxKeyShown {
		return ""
	}
	if !strings.Contains(key, ".") {
		for _, k := range schemaKeys {
			if _, name, ok := strings.Cut(k, "."); ok && name == key {
				return k
			}
		}
	}
	best, bestDist := "", 3
	for _, k := range schemaKeys {
		if d := editdist.Distance(key, k); d < bestDist {
			best, bestDist = k, d
		}
	}
	return best
}

// ExpandHome replaces a leading "~" (alone or followed by a path separator)
// with home. "~user" forms are left unchanged.
func ExpandHome(path, home string) string {
	if home == "" || !strings.HasPrefix(path, "~") {
		return path
	}
	if path == "~" {
		return home
	}
	if rest, ok := strings.CutPrefix(path, "~/"); ok {
		return filepath.Join(home, rest)
	}
	if rest, ok := strings.CutPrefix(path, `~\`); ok {
		return filepath.Join(home, rest)
	}
	return path
}
