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
		Mode               *string   `toml:"mode" want:"a string such as \"online\""`
		Registry           *string   `toml:"registry" want:"a string such as \"https://bcr.bazel.build\""`
		FallbackRegistries *[]string `toml:"fallback_registries" want:"an array of strings such as [\"https://bcr.bazel.build\"]"`
		Timeout            *string   `toml:"timeout" want:"a string such as \"30s\""`
	} `toml:"network" want:"a table such as [network]"`
	Cache struct {
		Dir *string `toml:"dir" want:"a string such as \"~/.cache/bz\""`
		TTL *string `toml:"ttl" want:"a string such as \"24h\""`
	} `toml:"cache" want:"a table such as [cache]"`
	Commands struct {
		Disabled *[]string `toml:"disabled" want:"an array of strings such as [\"audit\"]"`
	} `toml:"commands" want:"a table such as [commands]"`
}

// ParseFile decodes one configuration file into a layer of the given kind.
//
// Unknown keys are returned as warnings, since a mistyped security setting
// must not be silently ignored. A leading "~" in [cache] dir is expanded
// against home, and a relative [cache] dir is resolved against the file's
// directory. Entries of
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
	l.Settings.FallbackRegistries = s.Network.FallbackRegistries
	l.Settings.Timeout = s.Network.Timeout
	if s.Cache.Dir != nil {
		dir := ExpandHome(*s.Cache.Dir, home)
		if strings.TrimSpace(dir) != "" && !filepath.IsAbs(dir) {
			dir = filepath.Join(filepath.Dir(path), dir)
		}
		l.Settings.CacheDir = &dir
	}
	l.Settings.CacheTTL = s.Cache.TTL
	if s.Commands.Disabled != nil {
		list := make([]string, 0, len(*s.Commands.Disabled))
		for _, d := range *s.Commands.Disabled {
			if d = strings.TrimSpace(d); d != "" {
				list = append(list, d)
			}
		}
		l.Settings.Disabled = &list
	}
	return l, warnings, nil
}

const (
	maxKeyShown        = 64 // runes of an unknown key shown in a warning
	maxUnknownWarnings = 10 // unknown keys reported per file
)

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
		if known := suggestKey(key); known != "" {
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
