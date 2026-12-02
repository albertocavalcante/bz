package module

import (
	"encoding/json"
	"fmt"
	"io"
	"strings"

	ast "github.com/albertocavalcante/go-bzlmod-ast"
)

// Dep is a simplified dependency for output.
type Dep struct {
	Name    string `json:"name"`
	Version string `json:"version"`
	Dev     bool   `json:"dev_dependency,omitempty"`
	// DeclaredIn is the included file that declares the dependency; empty
	// for the root MODULE.bazel.
	DeclaredIn string `json:"declared_in,omitempty"`
}

// Extension is a simplified extension for output.
type Extension struct {
	Name          string `json:"name"`
	File          string `json:"file"`
	DevDependency bool   `json:"dev_dependency,omitempty"`
	Isolate       bool   `json:"isolate,omitempty"`
	DeclaredIn    string `json:"declared_in,omitempty"`
}

// Override kinds as they appear in Override.Type.
const (
	OverrideSingleVersion   = "single_version"
	OverrideMultipleVersion = "multiple_version"
)

// Kind is the override's name for output: its Type, except that a
// single_version_override that only names a registry is
// "single_version_registry", since it pins nothing.
func (o Override) Kind() string {
	if o.Type == OverrideSingleVersion && !o.Pins && o.Registry != "" {
		return "single_version_registry"
	}
	return o.Type
}

// FromDefaultRegistry reports whether bz's own registry still holds the module
// this override concerns, so its dependencies can be looked up there: a
// single_version_override or multiple_version_override that does not name a
// registry. Git, archive and local_path overrides replace the module's source,
// and a named registry is one bz does not query.
func (o Override) FromDefaultRegistry() bool {
	return (o.Type == OverrideSingleVersion || o.Type == OverrideMultipleVersion) && o.Registry == ""
}

// ResolvedVersion is the version Bazel selects from the registry: the pinned
// one for a single_version_override that sets "version", otherwise declared.
func (o Override) ResolvedVersion(declared string) string {
	if o.Pins {
		return o.Detail
	}
	return declared
}

// LookupVersion returns the registry version to look this override's module up
// at, and false when bz cannot look it up: the module comes from elsewhere
// (git, archive, local_path or an override that names a registry) or no version
// is known. A single_version_override that sets "version" supplies the version
// when the bazel_dep has none.
func (o Override) LookupVersion(declared string) (string, bool) {
	version := o.ResolvedVersion(declared)
	return version, o.FromDefaultRegistry() && version != ""
}

// Location renders where the override is declared as file:line:column, naming
// root for an override in the root MODULE.bazel.
func (o Override) Location(root string) string {
	file := root
	if o.DeclaredIn != "" {
		file = o.DeclaredIn
	}
	return fmt.Sprintf("%s:%d:%d", file, o.Line, o.Column)
}

// SkipReason says why bz leaves a module with this override alone.
func (o Override) SkipReason() string {
	switch {
	case o.Type == OverrideSingleVersion && o.Pins:
		return "the bazel_dep version has no effect"
	case o.Type == OverrideSingleVersion:
		return "bz queries only its own registry, not the override's"
	case o.Type == OverrideMultipleVersion:
		return "dependents are moved to an allowed version; bz does not choose among them"
	}
	return "Bazel does not take it from the registry"
}

// Override is a simplified override for output.
type Override struct {
	Type       string `json:"type"`
	Module     string `json:"module"`
	Detail     string `json:"detail,omitempty"`
	DeclaredIn string `json:"declared_in,omitempty"`

	// Pins is set for a single_version_override that sets "version".
	Pins bool `json:"-"`
	// Registry is the registry a single_version_override or
	// multiple_version_override names.
	Registry string `json:"-"`
	// Line and Column locate the override statement in its file.
	Line, Column int `json:"-"`
}

// Summary is a JSON-serializable summary of a MODULE.bazel file.
type Summary struct {
	Name       string      `json:"name,omitempty"`
	Version    string      `json:"version,omitempty"`
	Deps       []Dep       `json:"dependencies,omitempty"`
	Extensions []Extension `json:"extensions,omitempty"`
	Overrides  []Override  `json:"overrides,omitempty"`
}

// ToSummary converts File to a serializable Summary.
func (f *File) ToSummary() Summary {
	s := Summary{
		Name:    f.Name(),
		Version: f.Version(),
	}

	for _, d := range f.Deps {
		s.Deps = append(s.Deps, Dep{
			Name:    d.Name.String(),
			Version: d.VersionArg.Value,
			Dev:     d.DevDependency,

			DeclaredIn: f.includedFile(d),
		})
	}

	for _, e := range f.Extensions {
		s.Extensions = append(s.Extensions, Extension{
			Name:          e.ExtensionName.String(),
			File:          e.ExtensionFile.String(),
			DevDependency: e.DevDependency,
			Isolate:       e.Isolate,
			DeclaredIn:    f.includedFile(e),
		})
	}

	for _, o := range f.Overrides {
		ov := overrideToSummary(o)
		ov.DeclaredIn = f.includedFile(o)
		s.Overrides = append(s.Overrides, ov)
	}

	return s
}

func overrideToSummary(o ast.Override) Override {
	start := o.Span().Start
	ov := Override{
		Module: o.ModuleName().String(),
		Line:   start.Line,
		Column: start.Column,
	}

	switch v := o.(type) {
	case *ast.SingleVersionOverride:
		ov.Type = OverrideSingleVersion
		ov.Registry = v.Registry
		if !v.BazelVersion.IsEmpty() {
			ov.Detail = v.BazelVersion.String()
			ov.Pins = true
		}
	case *ast.MultipleVersionOverride:
		ov.Type = OverrideMultipleVersion
		ov.Registry = v.Registry
		versions := make([]string, 0, len(v.BazelVersions))
		for _, ver := range v.BazelVersions {
			versions = append(versions, ver.String())
		}
		ov.Detail = strings.Join(versions, ", ")
	case *ast.GitOverride:
		ov.Type = "git"
		if v.Commit != "" {
			ov.Detail = v.Commit[:min(12, len(v.Commit))]
		} else if v.Tag != "" {
			ov.Detail = v.Tag
		} else if v.Branch != "" {
			ov.Detail = v.Branch
		}
	case *ast.ArchiveOverride:
		ov.Type = "archive"
		if len(v.URLs) > 0 {
			ov.Detail = v.URLs[0]
		}
	case *ast.LocalPathOverride:
		ov.Type = "local_path"
		ov.Detail = v.Path
	}

	return ov
}

// FormatBazelDep returns a formatted bazel_dep() statement.
func FormatBazelDep(name, version string, dev bool) string {
	if dev {
		return fmt.Sprintf("bazel_dep(name = %q, version = %q, dev_dependency = True)\n", name, version)
	}
	return fmt.Sprintf("bazel_dep(name = %q, version = %q)\n", name, version)
}

// WriteJSON writes the summary as JSON.
func (f *File) WriteJSON(w io.Writer) error {
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	return enc.Encode(f.ToSummary())
}

// includedFile returns the included file that declared stmt, or "" for the
// root file.
func (f *File) includedFile(stmt ast.Statement) string {
	if o := f.OriginOf(stmt); !o.IsRoot() {
		return o.File
	}
	return ""
}
