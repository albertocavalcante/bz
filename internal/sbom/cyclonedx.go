package sbom

import (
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
	Type               string                       `json:"type"`
	Name               string                       `json:"name"`
	Version            string                       `json:"version,omitempty"`
	PURL               string                       `json:"purl,omitempty"`
	BOMRef             string                       `json:"bom-ref,omitempty"`
	ExternalReferences []CycloneDXExternalReference `json:"externalReferences,omitempty"`
	Properties         []CycloneDXProperty          `json:"properties,omitempty"`
}

// CycloneDXProperty is a name-value pair on a component.
type CycloneDXProperty struct {
	Name  string `json:"name"`
	Value string `json:"value"`
}

// yankedProperty names the property that records an allowed yanked version.
const yankedProperty = "bz:yanked"

// CycloneDXExternalReference points at a component's source archive
// ("distribution") or repository ("vcs").
type CycloneDXExternalReference struct {
	Type string `json:"type"`
	URL  string `json:"url"`
}

// CycloneDXDependency represents a dependency relationship.
type CycloneDXDependency struct {
	Ref       string   `json:"ref"`
	DependsOn []string `json:"dependsOn,omitempty"`
}

// CycloneDX builds a CycloneDX 1.4 BOM whose metadata component is the root
// module. A component is listed in dependencies only when its edges are
// known (g is transitive and the module is not DepsUnknown): the
// specification reads an entry without dependsOn as "no dependencies". The
// optional serialNumber is omitted because the specification asks for a new
// one on every generation, which would make identical inputs produce
// different bytes.
func CycloneDX(g Graph, meta Meta) (CycloneDXBOM, error) {
	g, err := checked(g)
	if err != nil {
		return CycloneDXBOM{}, err
	}

	root := cycloneDXComponent(g.Root, "application")
	bom := CycloneDXBOM{
		BOMFormat:   "CycloneDX",
		SpecVersion: "1.4",
		Version:     1,
		Metadata: &CycloneDXMetadata{
			Tools:     []CycloneDXTool{{Vendor: "bz", Name: "bz", Version: toolVersion(meta)}},
			Component: &root,
		},
		Components:   make([]CycloneDXComponent, 0, len(g.Deps)),
		Dependencies: []CycloneDXDependency{{Ref: root.BOMRef, DependsOn: g.Root.DirectDeps}},
	}
	if !meta.Created.IsZero() {
		bom.Metadata.Timestamp = meta.Created.UTC().Format(time.RFC3339)
	}

	for _, m := range g.Deps {
		comp := cycloneDXComponent(m, "library")
		if m.YankReason != "" {
			comp.Properties = []CycloneDXProperty{{Name: yankedProperty, Value: m.YankReason}}
		}
		bom.Components = append(bom.Components, comp)
		if g.Transitive && !m.DepsUnknown {
			bom.Dependencies = append(bom.Dependencies, CycloneDXDependency{Ref: comp.BOMRef, DependsOn: m.DirectDeps})
		}
	}
	return bom, nil
}

func cycloneDXComponent(m Module, kind string) CycloneDXComponent {
	comp := CycloneDXComponent{
		Type:    kind,
		Name:    displayName(m),
		Version: m.Version,
		PURL:    purl(m),
		BOMRef:  m.Key(),
	}
	if m.Source == nil {
		return comp
	}
	var ref CycloneDXExternalReference
	switch m.Source.Type {
	case "archive":
		ref.Type = "distribution"
		if u := cleanHTTPURL(m.Source.URL); u != nil {
			ref.URL = u.String()
		}
	case "git_repository":
		ref.Type = "vcs"
		if u := cleanHTTPURL(m.Source.Remote); u != nil {
			ref.URL = u.String()
		}
	}
	if ref.URL != "" {
		comp.ExternalReferences = []CycloneDXExternalReference{ref}
	}
	return comp
}
