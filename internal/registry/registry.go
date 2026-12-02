// Package registry provides abstractions for BCR-compatible module registries.
//
// A BCR-compatible registry follows this structure, as read by Bazel's
// IndexRegistry (src/main/java/com/google/devtools/build/lib/bazel/bzlmod,
// 9.3.3: modules/<name>/metadata.json, modules/<name>/<version>/MODULE.bazel
// and source.json, and bazel_registry.json at the root, which this package does not read):
//
//	modules/
//	├── <module_name>/
//	│   ├── metadata.json
//	│   └── <version>/
//	│       ├── MODULE.bazel
//	│       └── source.json
//
// This package supports multiple backends: filesystem, HTTP, and others.
package registry

import (
	"context"
	"errors"
	"path"

	"github.com/albertocavalcante/go-bzlmod-ast/bazelversion"

	"github.com/albertocavalcante/bz/internal/coord"
)

// Canonical directory and file names for BCR-compatible registries.
const (
	// ModulesDir is the root directory containing all modules.
	ModulesDir = "modules"

	// MetadataFile is the per-module metadata file.
	MetadataFile = "metadata.json"

	// ModuleBazelFile is the module definition file per version.
	ModuleBazelFile = "MODULE.bazel"

	// SourceFile contains source/archive information per version.
	SourceFile = "source.json"

	// IndexFile is an optional file listing all modules (for registries that support it).
	IndexFile = "index.json"
)

// Registry type identifiers.
const (
	TypeFile  = "file"
	TypeHTTP  = "http"
	TypeHTTPS = "https"
)

// Sentinel errors for registry operations.
var (
	// ErrModuleNotFound indicates the requested module does not exist.
	ErrModuleNotFound = errors.New("module not found")

	// ErrVersionNotFound indicates the requested version does not exist.
	ErrVersionNotFound = errors.New("version not found")

	// ErrListingNotSupported indicates the registry does not support listing modules.
	// Operations like Search will not work, but Get operations will.
	ErrListingNotSupported = errors.New("registry does not support module listing")

	// ErrInvalidRegistry indicates the registry URL/path is malformed.
	ErrInvalidRegistry = errors.New("invalid registry")
)

// Path builders for canonical registry structure.

// ModulePath returns the path to a module directory: modules/<name>
func ModulePath(name string) string {
	return path.Join(ModulesDir, name)
}

// MetadataPath returns the path to a module's metadata: modules/<name>/metadata.json
func MetadataPath(name string) string {
	return path.Join(ModulesDir, name, MetadataFile)
}

// NormalizeVersion returns the form of version a registry directory is named
// by: the release and prerelease without build metadata. Bazel builds registry
// URLs from Version.toString(), which is that normalized form
// (IndexRegistry.constructModuleFileUrl and Version.toString, Bazel 9.3.3), so
// "1.1.0+previous" is fetched from modules/<name>/1.1.0. A string that is not a
// Bazel version is returned unchanged.
func NormalizeVersion(version string) string {
	v, err := bazelversion.Parse(version)
	if err != nil || v.IsEmpty() {
		return version
	}
	return v.String()
}

// HasVersion reports whether versions lists version, comparing the normalized
// forms: Bazel ignores build metadata, so "1.0+a" and "1.0" are one version.
func HasVersion(versions []string, version string) bool {
	want := NormalizeVersion(version)
	for _, v := range versions {
		if NormalizeVersion(v) == want {
			return true
		}
	}
	return false
}

type literalVersionsKey struct{}

// WithLiteralVersions returns a context that makes registry reads address a
// version directory by the exact name given instead of the normalized form.
// A mirror copies a registry as it is, so it must read "1.1.0+abc" from the
// directory of that name, while Bazel-semantic lookups use NormalizeVersion.
func WithLiteralVersions(ctx context.Context) context.Context {
	return context.WithValue(ctx, literalVersionsKey{}, true)
}

// versionDir returns the directory name to read version from.
func versionDir(ctx context.Context, version string) string {
	if literal, _ := ctx.Value(literalVersionsKey{}).(bool); literal {
		return version
	}
	return NormalizeVersion(version)
}

// ModuleBazelPath returns the path to MODULE.bazel: modules/<name>/<version>/MODULE.bazel
func ModuleBazelPath(name, version string) string {
	return path.Join(ModulesDir, name, NormalizeVersion(version), ModuleBazelFile)
}

// SourcePath returns the path to source.json: modules/<name>/<version>/source.json
func SourcePath(name, version string) string {
	return path.Join(ModulesDir, name, NormalizeVersion(version), SourceFile)
}

func moduleBazelPathFor(ctx context.Context, name, version string) string {
	return path.Join(ModulesDir, name, versionDir(ctx, version), ModuleBazelFile)
}

func sourcePathFor(ctx context.Context, name, version string) string {
	return path.Join(ModulesDir, name, versionDir(ctx, version), SourceFile)
}

// ModulesIndexPath returns the path to the optional modules index: modules/index.json
func ModulesIndexPath() string {
	return path.Join(ModulesDir, IndexFile)
}

// Registry is the interface for BCR-compatible module registries.
type Registry interface {
	// GetMetadata fetches the metadata.json for a module.
	// Returns ErrModuleNotFound if the module does not exist.
	GetMetadata(ctx context.Context, module string) (*Metadata, error)

	// GetModuleBazel fetches the MODULE.bazel content for a specific version.
	// Returns ErrModuleNotFound or ErrVersionNotFound as appropriate.
	GetModuleBazel(ctx context.Context, module, version string) ([]byte, error)

	// ListModules returns all available module names.
	// Returns ErrListingNotSupported if the registry cannot enumerate modules.
	ListModules(ctx context.Context) ([]string, error)

	// Type returns the registry type identifier (file, http, https).
	Type() string

	// String returns a human-readable representation of the registry.
	String() string
}

// SourceGetter is an optional interface for registries that can fetch source.json.
// Not all registries support this, so callers should use type assertion.
type SourceGetter interface {
	// GetSource fetches the source.json content for a specific version.
	// Returns ErrModuleNotFound or ErrVersionNotFound as appropriate.
	GetSource(ctx context.Context, module, version string) ([]byte, error)
}

// VersionFileGetter reads a registry file relative to a module's version directory.
type VersionFileGetter interface {
	GetVersionFile(ctx context.Context, module, version, name string) ([]byte, error)
}

func versionFilePath(ctx context.Context, module, version, name string) (string, error) {
	if err := coord.Validate(module, version); err != nil {
		return "", err
	}
	relative := module + "/" + versionDir(ctx, version) + "/" + name
	if err := coord.ValidateRegistryPath(relative); err != nil {
		return "", err
	}
	return ModulesDir + "/" + relative, nil
}

// Metadata represents the contents of a module's metadata.json.
type Metadata struct {
	Homepage       string            `json:"homepage,omitempty"`
	Maintainers    []Maintainer      `json:"maintainers,omitempty"`
	Repository     []string          `json:"repository,omitempty"`
	Versions       []string          `json:"versions"`
	YankedVersions map[string]string `json:"yanked_versions,omitempty"`
}

// Maintainer represents a module maintainer.
type Maintainer struct {
	Name         string `json:"name,omitempty"`
	Email        string `json:"email,omitempty"`
	GitHub       string `json:"github,omitempty"`
	GitHubUserID int    `json:"github_user_id,omitempty"`
}
