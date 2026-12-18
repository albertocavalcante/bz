package publish

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"

	"github.com/albertocavalcante/bz/internal/registry"
)

// CatalogOptions selects how to order versions. Template is used only for
// a module with no previous entries or metadata.
type CatalogOptions struct {
	Order    VersionOrder
	Template []byte
}

// MetadataEdit retains the exact input for review. A nil Before means the
// file must be absent, distinct from an empty file.
type MetadataEdit struct {
	Path          string
	Before, After []byte
	BaseSHA256    [sha256.Size]byte
}

// CatalogPlan separates new version files from the shared catalog edit.
type CatalogPlan struct {
	Files         []Addition
	Metadata      *MetadataEdit
	name, version string
}

// PlanCatalog prepares a local archive entry and its metadata update together.
// An exact retry returns an empty plan. Neither case writes to root.
// It does not validate BCR-specific fields or generate a presubmit file.
func PlanCatalog(root *os.Root, release Release, archive io.Reader, opts CatalogOptions) (CatalogPlan, error) {
	return planCatalog(root, release, archive, opts, nil)
}

func planCatalog(root *os.Root, release Release, archive io.Reader, opts CatalogOptions, check func([]byte) error) (CatalogPlan, error) {
	s, files, err := planFiles(root, release, archive)
	if err != nil {
		return CatalogPlan{}, err
	}
	doc := s.catalog
	var before []byte
	if doc == nil {
		if err := checkFirstRelease(root, release.Name); err != nil {
			return CatalogPlan{}, err
		}
		doc, err = firstCatalog(opts.Template)
		if err != nil {
			return CatalogPlan{}, fmt.Errorf("%s/metadata.json: %w", release.Name, err)
		}
	} else {
		before = doc.raw
	}

	after, err := doc.insert(release.Version, opts.Order)
	if err != nil {
		return CatalogPlan{}, fmt.Errorf("%s/metadata.json: %w", release.Name, err)
	}
	// An unchanged entry can still violate the target registry's policy.
	if check != nil {
		if err := check(after); err != nil {
			return CatalogPlan{}, fmt.Errorf("%s/metadata.json: %w", release.Name, err)
		}
	}
	if len(files) == 0 {
		return CatalogPlan{}, nil
	}
	return CatalogPlan{
		name:    release.Name,
		version: release.Version,
		Files:   files,
		Metadata: &MetadataEdit{
			Path:       registry.MetadataPath(release.Name),
			Before:     before,
			After:      after,
			BaseSHA256: sha256.Sum256(before),
		},
	}, nil
}

func firstCatalog(template []byte) (*catalogDocument, error) {
	if len(template) == 0 {
		return nil, errors.New("supply a template for the first release")
	}
	doc, err := parseCatalog(template)
	if err != nil {
		return nil, err
	}
	if len(doc.Versions) != 0 || len(doc.YankedVersions) != 0 {
		return nil, errors.New("a first-release template needs empty versions and no yanks")
	}
	return doc, nil
}

// CheckBase rechecks the catalog and version directory before handoff.
// It does not reserve either path against a concurrent writer.
func (p CatalogPlan) CheckBase(root *os.Root) error {
	if p.Metadata == nil {
		return nil
	}
	s, err := readLocal(root, p.name, p.version)
	if err != nil {
		return err
	}
	if s.Files != nil {
		return fmt.Errorf("%w: %s@%s is no longer vacant", ErrConflict, p.name, p.version)
	}
	if s.catalog == nil && p.Metadata.Before == nil {
		return checkFirstRelease(root, p.name)
	}
	if s.catalog == nil || p.Metadata.Before == nil || sha256.Sum256(s.catalog.raw) != p.Metadata.BaseSHA256 {
		return fmt.Errorf("%w: %s changed since planning", ErrConflict, p.Metadata.Path)
	}
	return nil
}

// A two-file index may already host releases without metadata. Never create
// a new catalog that silently omits them.
func checkFirstRelease(root *os.Root, name string) error {
	module, err := openModule(root, name)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	defer module.Close()
	dir, err := module.Open(".")
	if err != nil {
		return err
	}
	defer dir.Close()
	if _, err = dir.Readdirnames(1); errors.Is(err, io.EOF) {
		return nil
	}
	if err != nil {
		return err
	}
	return fmt.Errorf("%w: %s already has entries without metadata.json", ErrIncomplete, name)
}
