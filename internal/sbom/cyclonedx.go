package sbom

import (
	"fmt"
	"time"
)

// CycloneDXBOM represents a CycloneDX 1.4 BOM.
type CycloneDXBOM struct {
	BOMFormat    string                `json:"bomFormat"`
	SpecVersion  string                `json:"specVersion"`
	Version      int                   `json:"version"`
	Metadata     *CycloneDXMetadata    `json:"metadata,omitempty"`
	Components   []CycloneDXComponent  `json:"components"`
	Dependencies []CycloneDXDependency `json:"dependencies,omitempty"`
}

// CycloneDXMetadata contains metadata for the CycloneDX BOM.
type CycloneDXMetadata struct {
	Timestamp string              `json:"timestamp,omitempty"`
	Tools     []CycloneDXTool     `json:"tools,omitempty"`
	Component *CycloneDXComponent `json:"component,omitempty"`
}

// CycloneDXTool represents a tool used to create the BOM.
type CycloneDXTool struct {
	Vendor  string `json:"vendor,omitempty"`
	Name    string `json:"name"`
	Version string `json:"version,omitempty"`
}

// CycloneDXComponent represents a component in the CycloneDX BOM.
type CycloneDXComponent struct {
	Type     string             `json:"type"`
	Name     string             `json:"name"`
	Version  string             `json:"version"`
	PURL     string             `json:"purl,omitempty"`
	BOMRef   string             `json:"bom-ref,omitempty"`
	Licenses []CycloneDXLicense `json:"licenses,omitempty"`
}

// CycloneDXLicense represents a license in CycloneDX format.
type CycloneDXLicense struct {
	License CycloneDXLicenseInfo `json:"license"`
}

// CycloneDXLicenseInfo contains license details.
type CycloneDXLicenseInfo struct {
	ID   string `json:"id,omitempty"`
	Name string `json:"name,omitempty"`
}

// CycloneDXDependency represents a dependency relationship.
type CycloneDXDependency struct {
	Ref       string   `json:"ref"`
	DependsOn []string `json:"dependsOn,omitempty"`
}

// CycloneDX builds a CycloneDX 1.4 BOM for root and deps. It omits the
// optional serialNumber: the specification asks for a new one on every
// generation, which would make identical inputs produce different bytes.
func CycloneDX(root Module, deps []Dependency, meta Meta) CycloneDXBOM {
	moduleName := rootName(root)
	deps = sortedDeps(deps)

	bom := CycloneDXBOM{
		BOMFormat:   "CycloneDX",
		SpecVersion: "1.4",
		Version:     1,
		Metadata: &CycloneDXMetadata{
			Tools: []CycloneDXTool{
				{
					Vendor:  "bz",
					Name:    "bz",
					Version: meta.ToolVersion,
				},
			},
			Component: &CycloneDXComponent{
				Type:    "application",
				Name:    moduleName,
				Version: root.Version,
				BOMRef:  fmt.Sprintf("%s@%s", moduleName, root.Version),
				PURL:    fmt.Sprintf("pkg:bazel/%s@%s", moduleName, root.Version),
			},
		},
		Components:   make([]CycloneDXComponent, 0, len(deps)),
		Dependencies: make([]CycloneDXDependency, 0),
	}
	if !meta.Created.IsZero() {
		bom.Metadata.Timestamp = meta.Created.UTC().Format(time.RFC3339)
	}

	for _, dep := range deps {
		bomRef := fmt.Sprintf("%s@%s", dep.Name, dep.Version)

		comp := CycloneDXComponent{
			Type:    "library",
			Name:    dep.Name,
			Version: dep.Version,
			PURL:    fmt.Sprintf("pkg:bazel/%s@%s", dep.Name, dep.Version),
			BOMRef:  bomRef,
		}

		if dep.License != "" {
			comp.Licenses = []CycloneDXLicense{
				{
					License: CycloneDXLicenseInfo{
						ID: dep.License,
					},
				},
			}
		}

		bom.Components = append(bom.Components, comp)

		bom.Dependencies = append(bom.Dependencies, CycloneDXDependency{
			Ref:       bomRef,
			DependsOn: dep.DirectDeps,
		})
	}

	return bom
}
