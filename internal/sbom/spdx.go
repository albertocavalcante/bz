package sbom

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	bzversion "github.com/albertocavalcante/bz/internal/version"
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
	VersionInfo      string            `json:"versionInfo"`
	DownloadLocation string            `json:"downloadLocation"`
	FilesAnalyzed    bool              `json:"filesAnalyzed"`
	LicenseConcluded string            `json:"licenseConcluded,omitempty"`
	LicenseDeclared  string            `json:"licenseDeclared,omitempty"`
	CopyrightText    string            `json:"copyrightText,omitempty"`
	ExternalRefs     []SPDXExternalRef `json:"externalRefs,omitempty"`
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

// SPDX builds an SPDX 2.3 document for root and deps. The document namespace
// ends with the SHA-256 of the rest of the document, so it changes exactly
// when the content does; SPDX 2.3 section 6.5 requires it to be unique per
// document version.
func SPDX(root Module, deps []Dependency, meta Meta) SPDXDocument {
	moduleName := rootName(root)
	deps = sortedDeps(deps)

	doc := SPDXDocument{
		SPDXVersion: "SPDX-2.3",
		DataLicense: "CC0-1.0",
		SPDXID:      "SPDXRef-DOCUMENT",
		Name:        moduleName,
		CreationInfo: SPDXCreationInfo{
			Created:  meta.Created.UTC().Format(time.RFC3339),
			Creators: []string{"Tool: bz"},
		},
		Packages:      make([]SPDXPackage, 0, len(deps)),
		Relationships: make([]SPDXRelationship, 0),
	}

	if v := meta.ToolVersion; v != "" && v != bzversion.UnsetVersion {
		doc.CreationInfo.Creators = []string{fmt.Sprintf("Tool: bz-%s", v)}
	}

	for _, dep := range deps {
		spdxID := fmt.Sprintf("SPDXRef-Package-%s-%s", sanitizeSPDXID(dep.Name), sanitizeSPDXID(dep.Version))

		pkg := SPDXPackage{
			SPDXID:           spdxID,
			Name:             dep.Name,
			VersionInfo:      dep.Version,
			DownloadLocation: dep.DownloadLocation,
			FilesAnalyzed:    false,
			ExternalRefs: []SPDXExternalRef{
				{
					ReferenceCategory: "PACKAGE-MANAGER",
					ReferenceType:     "purl",
					ReferenceLocator:  fmt.Sprintf("pkg:bazel/%s@%s", dep.Name, dep.Version),
				},
			},
		}

		if dep.License != "" {
			pkg.LicenseConcluded = dep.License
		} else {
			pkg.LicenseConcluded = "NOASSERTION"
		}
		pkg.CopyrightText = "NOASSERTION"

		doc.Packages = append(doc.Packages, pkg)

		doc.Relationships = append(doc.Relationships, SPDXRelationship{
			SPDXElementID:      "SPDXRef-DOCUMENT",
			RelationshipType:   "DESCRIBES",
			RelatedSPDXElement: spdxID,
		})
	}

	content, err := json.Marshal(doc)
	if err != nil {
		panic(fmt.Sprintf("sbom: marshal SPDX document: %v", err)) // only strings, bools, structs and slices: cannot fail
	}
	doc.DocumentNamespace = fmt.Sprintf("https://spdx.org/spdxdocs/%s-%s-%x",
		moduleName, root.Version, sha256.Sum256(content))
	return doc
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
