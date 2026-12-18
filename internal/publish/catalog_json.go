package publish

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/albertocavalcante/bz/internal/registry"
)

type catalogDocument struct {
	*registry.Metadata
	raw   []byte
	start int
	ends  []int
}

func parseCatalog(raw []byte) (*catalogDocument, error) {
	if len(raw) > registry.MaxFileBytes {
		return nil, fmt.Errorf("file exceeds %d-byte limit", registry.MaxFileBytes)
	}
	if !utf8.Valid(raw) {
		return nil, errors.New("expected UTF-8 JSON")
	}
	// Only these fields control registry lookups. Decoding maintainer IDs
	// into Go ints here would reject valid JSON Schema integers such as 7.0.
	var index *struct {
		Versions       []string          `json:"versions"`
		YankedVersions map[string]string `json:"yanked_versions"`
	}
	if err := json.Unmarshal(raw, &index); err != nil {
		return nil, err
	}
	if index == nil {
		return nil, errors.New("expected a metadata object")
	}
	doc := &catalogDocument{
		Metadata: &registry.Metadata{Versions: index.Versions, YankedVersions: index.YankedVersions},
		raw:      raw,
	}

	// Unmarshal accepts duplicate keys and matches struct fields without
	// regard to case. An edit must not hide a second version list or yank.
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	if err := doc.scan(dec, 0, ""); err != nil {
		return nil, err
	}
	return doc, nil
}

func (c *catalogDocument) scan(dec *json.Decoder, depth int, key string) error {
	token, err := dec.Token()
	if err != nil {
		return err
	}
	versions := depth == 1 && key == "versions"
	if versions && token == json.Delim('[') {
		c.start = int(dec.InputOffset())
	}
	if depth == 1 && key == "yanked_versions" && token != json.Delim('{') {
		return errors.New("expected a yanked_versions object")
	}
	if token != json.Delim('[') && token != json.Delim('{') {
		return nil
	}

	seen := make(map[string]bool)
	for dec.More() {
		var field string
		if token == json.Delim('{') {
			k, err := dec.Token()
			if err != nil {
				return err
			}
			field = k.(string)
			if seen[field] {
				return fmt.Errorf("duplicate key %q", field)
			}
			seen[field] = true
			if depth == 0 {
				for _, known := range []string{"versions", "yanked_versions"} {
					if field != known && strings.EqualFold(known, field) {
						return fmt.Errorf("use %q instead of %q", known, field)
					}
				}
			}
		}
		if depth == 1 && key == "yanked_versions" {
			reason, err := dec.Token()
			if err != nil {
				return err
			}
			if _, ok := reason.(string); !ok {
				return fmt.Errorf("expected a yank reason for %q", field)
			}
			continue
		}
		if err := c.scan(dec, depth+1, field); err != nil {
			return err
		}
		if versions {
			c.ends = append(c.ends, int(dec.InputOffset()))
		}
	}
	_, err = dec.Token()
	return err
}

func (c *catalogDocument) insert(version string, order VersionOrder) ([]byte, error) {
	if c.Versions == nil || c.start == 0 {
		return nil, errors.New("expected a versions array")
	}
	i, err := insertionIndex(c.Versions, version, order)
	if err != nil {
		return nil, err
	}
	if i < len(c.Versions) && c.Versions[i] == version {
		return c.raw, nil
	}
	offset, addition := c.splice(i, strconv.Quote(version))
	if len(c.raw)+len(addition) > registry.MaxFileBytes {
		return nil, fmt.Errorf("updated file exceeds %d-byte limit", registry.MaxFileBytes)
	}
	result := make([]byte, 0, len(c.raw)+len(addition))
	result = append(result, c.raw[:offset]...)
	result = append(result, addition...)
	return append(result, c.raw[offset:]...), nil
}

// Only insert bytes. Re-encoding the array would also rewrite old escapes,
// separators and line endings in a maintainer's file.
func (c *catalogDocument) splice(i int, quoted string) (int, string) {
	if len(c.ends) == 0 {
		line := c.raw[bytes.LastIndexByte(c.raw[:c.start], '\n')+1 : c.start]
		indent := string(line[:len(line)-len(bytes.TrimLeft(line, " \t"))])
		if indent == "" {
			return c.start, quoted
		}
		newline := "\n"
		if bytes.Contains(c.raw, []byte("\r\n")) {
			newline = "\r\n"
		}
		return c.start, newline + indent + indent + quoted + newline + indent
	}

	// Validated versions are strings, so the first quote starts the item.
	first := c.start + bytes.IndexByte(c.raw[c.start:c.ends[0]], '"')
	separator := "," + string(c.raw[c.start:first])
	if len(c.ends) > 1 {
		gap := c.raw[c.ends[0]:c.ends[1]]
		separator = string(gap[:bytes.IndexByte(gap, '"')])
	}
	if i == 0 {
		return first, quoted + separator
	}
	return c.ends[i-1], separator + quoted
}
