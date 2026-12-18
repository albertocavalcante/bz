package publish

import (
	"bytes"
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestInsertVersion(t *testing.T) {
	const prefix = `{"internal":{"versions":[4.0]},"versions":`
	const suffix = `,"yanked_versions":{"1":"bad"},"deprecated":"moved"}`
	for _, tc := range []struct{ name, original, want string }{
		{"first release", "{\n    \"versions\": []\n}\n", "{\n    \"versions\": [\n        \"1.10\"\n    ]\n}\n"},
		{"backport", prefix + `["1.9","2"]` + suffix, prefix + `["1.9","1.10","2"]` + suffix},
		{"preserve escapes", `{"versions":["\u0031.9", "2"]}`, `{"versions":["\u0031.9", "1.10", "2"]}`},
		{"prepend", `{"versions":["2", "3"]}`, `{"versions":["1.10", "2", "3"]}`},
		{"prerelease", "{\r\n  \"versions\": [\r\n    \"1.10-rc.2\"\r\n  ]\r\n}",
			"{\r\n  \"versions\": [\r\n    \"1.10-rc.2\",\r\n    \"1.10\"\r\n  ]\r\n}"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			raw := []byte(tc.original)
			doc, err := parseCatalog(raw)
			require.NoError(t, err)
			got, err := doc.insert("1.10", BazelOrder)
			require.NoError(t, err)
			require.Equal(t, tc.want, string(got))
			require.Equal(t, tc.original, string(raw))
			retry, err := parseCatalog(got)
			require.NoError(t, err)
			again, err := retry.insert("1.10", BazelOrder)
			require.NoError(t, err)
			require.Equal(t, tc.want, string(again))
		})
	}
}

func TestAmbiguousCatalog(t *testing.T) {
	for _, tc := range []struct{ raw, want string }{
		{`{"versions":[],"vers\u0069ons":[]}`, `duplicate key "versions"`},
		{`{"extra":[{"a":1,"a":2}],"versions":[]}`, `duplicate key "a"`},
		{`{"Versions":[],"versions":[]}`, `use "versions" instead of "Versions"`},
		{`{"versions":[],"yanked_versions":null}`, "expected a yanked_versions object"},
		{`{"versions":[],"yanked_versions":{"2":null}}`, `expected a yank reason for "2"`},
		{"{\"versions\":[],\"x\":\"\xff\"}", "expected UTF-8 JSON"},
	} {
		got, err := parseCatalog([]byte(tc.raw))
		require.EqualError(t, err, tc.want)
		require.Nil(t, got)
	}
}

func TestInvalidVersionList(t *testing.T) {
	for _, tc := range []struct{ raw, want string }{
		{`{}`, "expected a versions array"},
		{`{"versions":null}`, "expected a versions array"},
		{`{"versions":["2","1"]}`, `versions out of order at "1"`},
		{`{"versions":["1","1"]}`, `duplicate version "1"`},
		{`{"versions":["1+build"]}`, `version "1+build" resolves to "1"`},
	} {
		doc, err := parseCatalog([]byte(tc.raw))
		require.NoError(t, err)
		got, err := doc.insert("3", BazelOrder)
		require.EqualError(t, err, tc.want)
		require.Nil(t, got)
	}
}

func FuzzCatalog(f *testing.F) {
	f.Add([]byte("{\n    \"versions\": [],\n    \"yanked_versions\": {}\n}\n"))
	f.Add([]byte(`{"versions":["1.9","2"],"yanked_versions":{"1.9":"reason"}}`))
	f.Add([]byte(`{"versions":[],"v\u0065rsions":["1.10"]}`))
	f.Fuzz(func(t *testing.T, input []byte) {
		if len(input) > 1<<16 {
			t.Skip()
		}
		before := bytes.Clone(input)
		doc, err := parseCatalog(input)
		if err != nil {
			return
		}
		got, err := doc.insert("1.10", BazelOrder)
		require.Equal(t, before, input)
		if err != nil {
			require.Nil(t, got)
			return
		}
		var old, next map[string]json.RawMessage
		require.NoError(t, json.Unmarshal(input, &old))
		require.NoError(t, json.Unmarshal(got, &next))
		var vs []string
		require.NoError(t, json.Unmarshal(next["versions"], &vs))
		require.Contains(t, vs, "1.10")
		delete(old, "versions")
		delete(next, "versions")
		require.Equal(t, old, next)
	})
}
