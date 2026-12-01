package sbom

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/santhosh-tekuri/jsonschema/v6"
)

// Official JSON schemas, vendored unmodified in testdata/schema:
//
//	spdx-2.3.schema.json (SPDX 2.3.1, sha256 4126dc29...e3212):
//	  https://github.com/spdx/spdx-spec/blob/03e110136bf4fc22a8503617c615a1bf73a1a88d/schemas/spdx-schema.json
//	bom-1.4.schema.json, spdx.schema.json, jsf-0.82.schema.json (CycloneDX 1.4 tag):
//	  https://github.com/CycloneDX/specification/tree/ccbf7b5781ef534cd62616e3c4221004c7c82a66/schema
var schemas = map[string]struct {
	id    string
	files map[string]string // $id -> file
}{
	"spdx": {
		id:    "http://spdx.org/rdf/terms/2.3",
		files: map[string]string{"http://spdx.org/rdf/terms/2.3": "spdx-2.3.schema.json"},
	},
	"cyclonedx": {
		id: "http://cyclonedx.org/schema/bom-1.4.schema.json",
		files: map[string]string{
			"http://cyclonedx.org/schema/bom-1.4.schema.json":  "bom-1.4.schema.json",
			"http://cyclonedx.org/schema/spdx.schema.json":     "spdx.schema.json",
			"http://cyclonedx.org/schema/jsf-0.82.schema.json": "jsf-0.82.schema.json",
		},
	},
}

func compileSchema(t *testing.T, format string) *jsonschema.Schema {
	t.Helper()
	c := jsonschema.NewCompiler()
	c.AssertFormat()
	for id, file := range schemas[format].files {
		f, err := os.Open(filepath.Join("testdata", "schema", file))
		if err != nil {
			t.Fatal(err)
		}
		doc, err := jsonschema.UnmarshalJSON(f)
		_ = f.Close()
		if err != nil {
			t.Fatal(err)
		}
		if err := c.AddResource(id, doc); err != nil {
			t.Fatal(err)
		}
	}
	sch, err := c.Compile(schemas[format].id)
	if err != nil {
		t.Fatal(err)
	}
	return sch
}

func TestSchemaValid(t *testing.T) {
	compiled := map[string]*jsonschema.Schema{"spdx": compileSchema(t, "spdx"), "cyclonedx": compileSchema(t, "cyclonedx")}
	for name, doc := range goldenDocs(t) {
		t.Run(name, func(t *testing.T) {
			data, err := json.Marshal(doc)
			if err != nil {
				t.Fatal(err)
			}
			inst, err := jsonschema.UnmarshalJSON(bytes.NewReader(data))
			if err != nil {
				t.Fatal(err)
			}
			format := "cyclonedx"
			if _, ok := doc.(SPDXDocument); ok {
				format = "spdx"
			}
			if err := compiled[format].Validate(inst); err != nil {
				t.Errorf("%s does not validate against the %s schema:\n%v", name, format, err)
			}
		})
	}
}

// TestSchemaRejectsInvalid shows the schemas are strict enough to matter.
func TestSchemaRejectsInvalid(t *testing.T) {
	tests := []struct {
		format, doc string
	}{
		{"spdx", `{"spdxVersion":"SPDX-2.3","dataLicense":"CC0-1.0","SPDXID":"SPDXRef-DOCUMENT","name":"x",` +
			`"documentNamespace":"https://x","creationInfo":{"created":"2026-01-01T00:00:00Z","creators":["Tool: bz"]},` +
			`"packages":[{"SPDXID":"SPDXRef-Package-a_b","name":"a_b","downloadLocation":"NOASSERTION"}]}`},
		{"spdx", `{"spdxVersion":"SPDX-2.3","dataLicense":"CC0-1.0","SPDXID":"SPDXRef-DOCUMENT","name":"x",` +
			`"documentNamespace":"https://x","creationInfo":{"created":"2026-01-01T00:00:00Z","creators":["Tool: bz"]},` +
			`"packages":[{"SPDXID":"SPDXRef-Package-a","name":"a"}]}`},
		{"cyclonedx", `{"bomFormat":"CycloneDX","specVersion":"1.4","version":1,"components":[{"name":"a"}]}`},
		{"cyclonedx", `{"bomFormat":"CycloneDX","specVersion":"1.4","version":1,"components":[],"dependencies":[{"ref":"a","dependsOn":["b","b"]}]}`},
	}
	for _, tt := range tests {
		inst, err := jsonschema.UnmarshalJSON(bytes.NewReader([]byte(tt.doc)))
		if err != nil {
			t.Fatal(err)
		}
		if compileSchema(t, tt.format).Validate(inst) == nil {
			t.Errorf("%s schema accepted %s", tt.format, tt.doc)
		}
	}
}

// TestReferences checks the rules the schemas cannot express: element IDs
// and bom-refs are unique, every reference resolves, and the SPDX document
// DESCRIBES exactly the root package.
func TestReferences(t *testing.T) {
	for name, doc := range goldenDocs(t) {
		t.Run(name, func(t *testing.T) {
			defined := map[string]bool{}
			define := func(id string) {
				if defined[id] {
					t.Errorf("%q is defined twice", id)
				}
				defined[id] = true
			}
			var refs []string
			switch d := doc.(type) {
			case SPDXDocument:
				define(d.SPDXID)
				for _, p := range d.Packages {
					define(p.SPDXID)
				}
				var describes []string
				for _, r := range d.Relationships {
					refs = append(refs, r.SPDXElementID, r.RelatedSPDXElement)
					if r.RelationshipType == "DESCRIBES" {
						describes = append(describes, r.SPDXElementID+" "+r.RelatedSPDXElement)
					}
				}
				if want := []string{"SPDXRef-DOCUMENT " + d.Packages[0].SPDXID}; !slices.Equal(describes, want) {
					t.Errorf("DESCRIBES = %q, want %q", describes, want)
				}
			case CycloneDXBOM:
				define(d.Metadata.Component.BOMRef)
				for _, c := range d.Components {
					define(c.BOMRef)
				}
				for _, dep := range d.Dependencies {
					refs = append(refs, dep.Ref)
					refs = append(refs, dep.DependsOn...)
				}
			}
			for _, ref := range refs {
				if !defined[ref] {
					t.Errorf("reference %q is not defined", ref)
				}
			}
		})
	}
}
