package sbom

import (
	"cmp"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"net/url"
	"strings"
	"time"
)

// SPDXDocument represents an SPDX 2.3 document.
type SPDXDocument struct {
	SPDXVersion       string             `json:"spdxVersion"`
	DataLicense       string             `json:"dataLicense"`
	SPDXID            string             `json:"SPDXID"`
	Name              string             `json:"name"`
	DocumentNamespace string             `json:"documentNamespace"`
	CreationInfo      SPDXCreationInfo   `json:"creationInfo"`
	Packages          []SPDXPackage      `json:"packages"`
	Relationships     []SPDXRelationship `json:"relationships,omitempty"`
}

// SPDXCreationInfo contains creation information for the SPDX document.
type SPDXCreationInfo struct {
	Created  string   `json:"created"`
	Creators []string `json:"creators"`
}

// SPDXPackage represents a package in the SPDX document.
type SPDXPackage struct {
	SPDXID           string            `json:"SPDXID"`
	Name             string            `json:"name"`
	VersionInfo      string            `json:"versionInfo,omitempty"`
	DownloadLocation string            `json:"downloadLocation"`
	FilesAnalyzed    bool              `json:"filesAnalyzed"`
	LicenseConcluded string            `json:"licenseConcluded,omitempty"`
	LicenseDeclared  string            `json:"licenseDeclared,omitempty"`
	CopyrightText    string            `json:"copyrightText,omitempty"`
	ExternalRefs     []SPDXExternalRef `json:"externalRefs,omitempty"`
	Annotations      []SPDXAnnotation  `json:"annotations,omitempty"`
}

// SPDXAnnotation is a comment on a package (SPDX 2.3 clause 12).
type SPDXAnnotation struct {
	AnnotationDate string `json:"annotationDate"`
	AnnotationType string `json:"annotationType"`
	Annotator      string `json:"annotator"`
	Comment        string `json:"comment"`
}

// SPDXExternalRef represents an external reference in SPDX.
type SPDXExternalRef struct {
	ReferenceCategory string `json:"referenceCategory"`
	ReferenceType     string `json:"referenceType"`
	ReferenceLocator  string `json:"referenceLocator"`
}

// SPDXRelationship represents a relationship between SPDX elements.
type SPDXRelationship struct {
	SPDXElementID      string `json:"spdxElementId"`
	RelationshipType   string `json:"relationshipType"`
	RelatedSPDXElement string `json:"relatedSpdxElement"`
}

// noAssertion is the SPDX value for "no information".
const noAssertion = "NOASSERTION"

// SPDX builds an SPDX 2.3 document that DESCRIBES the root module, with a
// DEPENDS_ON relationship for each dependency edge. The document namespace
// ends with the SHA-256 of the rest of the document, so it changes exactly
// when the content does; SPDX 2.3 section 6.5 requires it to be unique per
// document version.
func SPDX(g Graph, meta Meta) (SPDXDocument, error) {
	g, err := checked(g)
	if err != nil {
		return SPDXDocument{}, err
	}

	doc := SPDXDocument{
		SPDXVersion: "SPDX-2.3",
		DataLicense: "CC0-1.0",
		SPDXID:      "SPDXRef-DOCUMENT",
		Name:        displayName(g.Root),
		CreationInfo: SPDXCreationInfo{
			Created:  meta.Created.UTC().Format(time.RFC3339),
			Creators: []string{"Tool: bz"},
		},
		Packages:      make([]SPDXPackage, 0, len(g.Deps)+1),
		Relationships: []SPDXRelationship{{"SPDXRef-DOCUMENT", "DESCRIBES", spdxID(g.Root)}},
	}
	if v := toolVersion(meta); v != "" {
		doc.CreationInfo.Creators = []string{"Tool: bz-" + v}
	}

	ids := map[string]string{g.Root.Key(): spdxID(g.Root)}
	for _, m := range g.Deps {
		ids[m.Key()] = spdxID(m)
	}
	for _, m := range append([]Module{g.Root}, g.Deps...) {
		pkg := spdxPackage(m)
		if m.YankReason != "" {
			pkg.Annotations = []SPDXAnnotation{{
				AnnotationDate: doc.CreationInfo.Created,
				AnnotationType: "OTHER",
				Annotator:      doc.CreationInfo.Creators[0],
				Comment:        yankedComment(m),
			}}
		}
		doc.Packages = append(doc.Packages, pkg)
		for _, dep := range m.DirectDeps {
			doc.Relationships = append(doc.Relationships, SPDXRelationship{spdxID(m), "DEPENDS_ON", ids[dep]})
		}
		if m.DepsUnknown && g.Transitive {
			// SPDX 2.3 clause 11.1: NOASSERTION as the related element means
			// the targets are unknown.
			doc.Relationships = append(doc.Relationships, SPDXRelationship{spdxID(m), "DEPENDS_ON", noAssertion})
		}
	}

	content, err := json.Marshal(doc)
	if err != nil {
		panic(fmt.Sprintf("sbom: marshal SPDX document: %v", err)) // only strings, bools, structs and slices: cannot fail
	}
	name := url.PathEscape(displayName(g.Root))
	if g.Root.Version != "" {
		name += "-" + g.Root.Version
	}
	doc.DocumentNamespace = fmt.Sprintf("https://spdx.org/spdxdocs/%s-%x", name, sha256.Sum256(content))
	return doc, nil
}

func spdxPackage(m Module) SPDXPackage {
	pkg := SPDXPackage{
		SPDXID:           spdxID(m),
		Name:             displayName(m),
		VersionInfo:      m.Version,
		DownloadLocation: downloadLocation(m.Source),
		LicenseConcluded: noAssertion,
		LicenseDeclared:  noAssertion,
		CopyrightText:    noAssertion,
	}
	if p := purl(m); p != "" {
		pkg.ExternalRefs = []SPDXExternalRef{{"PACKAGE-MANAGER", "purl", p}}
	}
	return pkg
}

// downloadLocation returns the SPDX 2.3 downloadLocation (clause 7.7): the
// archive URL, a git+<remote>@<revision> VCS location, or NOASSERTION for a
// local path or anything that is not an HTTP(S) URL.
func downloadLocation(s *Source) string {
	if s == nil {
		return noAssertion
	}
	switch s.Type {
	case "archive":
		if u := cleanHTTPURL(s.URL); u != nil {
			return u.String()
		}
	case "git_repository":
		if u := cleanHTTPURL(s.Remote); u != nil {
			if rev := cmp.Or(s.Commit, s.Tag, s.Branch); rev != "" {
				return "git+" + u.String() + "@" + rev
			}
			return "git+" + u.String()
		}
	}
	return noAssertion
}

// spdxID returns a readable package ID. SPDX IDs allow only letters, digits,
// '.' and '-', so modules such as a_b and a-b would collide; the suffix, a
// hash of the module key, keeps them apart.
func spdxID(m Module) string {
	readable := cmp.Or(sanitizeSPDXID(m.Name), "root")
	if m.Version != "" {
		readable += "-" + sanitizeSPDXID(m.Version)
	}
	sum := sha256.Sum256([]byte(m.Key()))
	return fmt.Sprintf("SPDXRef-Package-%s-%x", readable, sum[:8])
}

// sanitizeSPDXID replaces characters that SPDX IDs do not allow; an ID may
// contain only letters, digits, '.' and '-'.
func sanitizeSPDXID(s string) string {
	result := strings.Builder{}
	for _, r := range s {
		switch {
		case (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z'):
			result.WriteRune(r)
		case r >= '0' && r <= '9':
			result.WriteRune(r)
		case r == '.' || r == '-':
			result.WriteRune(r)
		default:
			result.WriteRune('-')
		}
	}
	return result.String()
}
