// Package sbom builds SPDX 2.3 and CycloneDX 1.4 documents that describe a
// Bazel module and its dependencies.
package sbom

import (
	"fmt"
	"strings"
	"time"

	"github.com/albertocavalcante/bz/internal/registry"
)

// Module identifies the module the document is generated for.
type Module struct {
	Name    string
	Version string
}

// Dependency is one module version listed in the document.
type Dependency struct {
	Name             string
	Version          string
	DownloadLocation string
	License          string
	DirectDeps       []string // name@version of each direct dependency
}

// Meta holds the document fields that do not come from the dependency graph.
type Meta struct {
	Created     time.Time
	UUID        string
	ToolVersion string
}

// DownloadLocation constructs a download URL for a module.
func DownloadLocation(registryURL, name, ver string) string {
	// Handle file:// URLs
	if strings.HasPrefix(registryURL, "file://") || strings.HasPrefix(registryURL, "/") {
		return fmt.Sprintf("%s/modules/%s/%s/source.tar.gz", registryURL, name, ver)
	}

	// For BCR, use the canonical URL format
	if strings.Contains(registryURL, "bcr.bazel.build") || registryURL == registry.DefaultBCR {
		return fmt.Sprintf("https://bcr.bazel.build/modules/%s/%s/source.tar.gz", name, ver)
	}

	// Generic HTTP/HTTPS registry
	return fmt.Sprintf("%s/modules/%s/%s/source.tar.gz", strings.TrimSuffix(registryURL, "/"), name, ver)
}

func rootName(root Module) string {
	if root.Name == "" {
		return "unknown"
	}
	return root.Name
}
