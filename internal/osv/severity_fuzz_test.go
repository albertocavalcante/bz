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
	for _, data := range seedRecords(f) {
		var v osvVuln
		if err := json.Unmarshal(data, &v); err != nil {
			f.Fatal(err)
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

// FuzzRecordSeverity checks that any decodable record gets a defined rating,
// and UNKNOWN whenever one of its CVSS v3 or v4 vectors for the package does
// not parse. Seeds are the real records in testdata.
func FuzzRecordSeverity(f *testing.F) {
	for _, data := range seedRecords(f) {
		f.Add(data, "django", "Bitnami")
	}

	f.Fuzz(func(t *testing.T, data []byte, name, ecosystem string) {
		var v osvVuln
		if json.Unmarshal(data, &v) != nil {
			return
		}
		pkg := Package{name, ecosystem}
		got := recordSeverity(&v, pkg)
		switch got {
		case SeverityCritical, SeverityHigh, SeverityMedium, SeverityLow, SeverityNone, SeverityUnknown:
		default:
			t.Fatalf("recordSeverity = %q, not a defined rating", got)
		}
		entries := v.Severity
		for _, a := range v.Affected {
			if a.Package == pkg {
				entries = append(entries, a.Severity...)
			}
		}
		for _, e := range entries {
			if (e.Type == cvssV3 || e.Type == cvssV4) && cvssSeverity(e.Type, e.Score) == SeverityUnknown && got != SeverityUnknown {
				t.Fatalf("recordSeverity = %s despite the unparsable %s entry %q", got, e.Type, e.Score)
			}
		}
	})
}

// seedRecords returns the bytes of every record in testdata.
func seedRecords(f *testing.F) [][]byte {
	files, err := filepath.Glob(filepath.Join("testdata", "*.json"))
	if err != nil || len(files) == 0 {
		f.Fatalf("no seed records: %v", err)
	}
	records := make([][]byte, 0, len(files))
	for _, file := range files {
		data, err := os.ReadFile(file)
		if err != nil {
			f.Fatal(err)
		}
		records = append(records, data)
	}
	return records
}
