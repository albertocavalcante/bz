package osv

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// FuzzCVSSSeverity checks that any severity entry, however malformed, gets one
// of the defined ratings and that only a vector of the entry's CVSS version is
// rated. Seeds are the entries of the real records in testdata.
func FuzzCVSSSeverity(f *testing.F) {
	files, err := filepath.Glob(filepath.Join("testdata", "*.json"))
	if err != nil || len(files) == 0 {
		f.Fatalf("no seed records: %v", err)
	}
	for _, file := range files {
		data, err := os.ReadFile(file)
		if err != nil {
			f.Fatal(err)
		}
		var v osvVuln
		if err := json.Unmarshal(data, &v); err != nil {
			f.Fatalf("%s: %v", file, err)
		}
		entries := v.Severity
		for _, a := range v.Affected {
			entries = append(entries, a.Severity...)
		}
		for _, e := range entries {
			f.Add(e.Type, e.Score)
		}
	}

	f.Fuzz(func(t *testing.T, typ, vector string) {
		got := cvssSeverity(typ, vector)
		switch got {
		case SeverityCritical, SeverityHigh, SeverityMedium, SeverityLow, SeverityNone:
		case SeverityUnknown:
			return
		default:
			t.Fatalf("cvssSeverity(%q, %q) = %q, not a defined rating", typ, vector, got)
		}
		v3 := typ == cvssV3 && (strings.HasPrefix(vector, "CVSS:3.0/") || strings.HasPrefix(vector, "CVSS:3.1/"))
		v4 := typ == cvssV4 && strings.HasPrefix(vector, "CVSS:4.0/")
		if !v3 && !v4 {
			t.Fatalf("cvssSeverity(%q, %q) = %s, want UNKNOWN for a vector of another version", typ, vector, got)
		}
	})
}
