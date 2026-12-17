package publish

import (
	"fmt"
	"io"

	"github.com/albertocavalcante/go-bcr/source"
	ast "github.com/albertocavalcante/go-bzlmod-ast"

	"github.com/albertocavalcante/bz/internal/coord"
	"github.com/albertocavalcante/bz/internal/module"
	"github.com/albertocavalcante/bz/internal/registry"
)

// InspectArchive checks the module at an explicit tar.gz root and returns the
// original MODULE.bazel bytes and compressed archive integrity. An empty
// stripPrefix selects the archive root. Includes are not followed.
func InspectArchive(r io.Reader, name, stripPrefix string) (source.File, error) {
	if err := coord.ValidateModuleName(name); err != nil {
		return source.File{}, err
	}

	// Preserve ambiguous segments for the archive reader to reject.
	manifest := registry.ModuleBazelFile
	if stripPrefix != "" {
		manifest = stripPrefix + "/" + manifest
	}
	file, err := source.ReadTarGz(r, manifest, source.Limits{
		CompressedBytes: 256 << 20,
		TarBytes:        1 << 30,
		FileBytes:       1 << 20,
		Entries:         100_000,
	})
	if err != nil {
		return source.File{}, fmt.Errorf("read %q from source archive: %w", manifest, err)
	}
	if _, err := parseIdentity(manifest, file.Data, name); err != nil {
		return source.File{}, err
	}
	return file, nil
}

func parseIdentity(path string, data []byte, name string) (*ast.ModuleDecl, error) {
	parsed, err := module.LoadContent(path, data)
	if err != nil {
		return nil, err
	}

	// File.Module retains only the last declaration.
	count := 0
	for _, stmt := range parsed.Raw().Statements {
		if _, ok := stmt.(*ast.ModuleDecl); ok {
			count++
		}
	}
	if count != 1 {
		return nil, fmt.Errorf("%s: expected one module() declaration, found %d", path, count)
	}
	if parsed.Name() == "" {
		return nil, fmt.Errorf("%s: module() requires a literal name for publication", path)
	}
	if parsed.Name() != name {
		return nil, fmt.Errorf("%s: module name %q does not match %q", path, parsed.Name(), name)
	}
	return parsed.Module, nil
}
