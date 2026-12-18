package publish

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"strconv"
	"strings"

	"github.com/albertocavalcante/bz/internal/display"
	"github.com/albertocavalcante/bz/internal/registry"
)

// Release identifies a module and its root inside a tar.gz archive.
// URL is the intended download location, not evidence of its contents.
type Release struct {
	Name        string
	Version     string
	URL         string
	StripPrefix string
}

// Addition describes a registry-relative file that must still be absent at apply time.
type Addition struct {
	Path   string
	Data   []byte
	SHA256 [sha256.Size]byte
}

// PlanPlain proposes two files for a minimal index, or no changes on an exact
// retry. It reads the supplied archive and registry without fetching the URL.
func PlanPlain(root *os.Root, release Release, archive io.Reader) ([]Addition, error) {
	s, files, err := planFiles(root, release, archive)
	if err != nil {
		return nil, err
	}
	// Without a metadata update, a retry would find an unlisted version.
	if s.Metadata != nil && len(files) != 0 {
		return nil, fmt.Errorf("%w: %s@%s needs a metadata.json update", ErrIncomplete, release.Name, release.Version)
	}
	return files, nil
}

func planFiles(root *os.Root, release Release, archive io.Reader) (localSnapshot, []Addition, error) {
	if err := validateRelease(release.Name, release.Version); err != nil {
		return localSnapshot{}, nil, err
	}
	if !validArchiveURL(release.URL) {
		// A parse error can include the entire URL, including credentials.
		return localSnapshot{}, nil, errors.New("source.json: provide an HTTPS archive URL with a host and file path, without credentials, query or fragment")
	}
	file, err := InspectArchive(archive, release.Name, release.StripPrefix)
	if err != nil {
		return localSnapshot{}, nil, err
	}
	manifest, err := StampModule(file.Data, release.Name, release.Version)
	if err != nil {
		return localSnapshot{}, nil, err
	}
	source, err := release.sourceJSON(file.Integrity)
	if err != nil {
		return localSnapshot{}, nil, err
	}
	s, err := readLocal(root, release.Name, release.Version)
	if err != nil {
		return localSnapshot{}, nil, err
	}
	state, err := s.Compare(release.Name, release.Version, map[string][]byte{
		registry.ModuleBazelFile: manifest,
		registry.SourceFile:      source,
	})
	if err != nil || state == Unchanged {
		return s, nil, err
	}
	return s, []Addition{
		{Path: registry.ModuleBazelPath(release.Name, release.Version), Data: manifest, SHA256: sha256.Sum256(manifest)},
		{Path: registry.SourcePath(release.Name, release.Version), Data: source, SHA256: sha256.Sum256(source)},
	}, nil
}

func (r Release) sourceJSON(integrity string) ([]byte, error) {
	// Retries compare bytes. Keep the template field order even if the SDK
	// adds fields or changes its decoding model.
	source := struct {
		URL         string `json:"url"`
		StripPrefix string `json:"strip_prefix,omitempty"`
		Integrity   string `json:"integrity"`
		ArchiveType string `json:"archive_type,omitempty"`
	}{URL: r.URL, StripPrefix: r.StripPrefix, Integrity: integrity}
	// Bazel's http_archive infers the format from the URL. An artifact store
	// can use an opaque path (https://bazel.build/rules/lib/repo/http#http_archive-type).
	if !strings.HasSuffix(r.URL, ".tar.gz") && !strings.HasSuffix(r.URL, ".tgz") {
		source.ArchiveType = "tar.gz"
	}
	data, err := json.MarshalIndent(source, "", "    ")
	if err != nil {
		return nil, fmt.Errorf("encode source.json: %w", err)
	}
	return append(data, '\n'), nil
}

func validArchiveURL(raw string) bool {
	if strings.ContainsAny(raw, "?#") {
		return false
	}
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil || u.String() != raw {
		return false
	}
	if u.Path == "" || strings.HasSuffix(u.Path, "/") || !display.Printable(u.Path) {
		return false
	}
	if strings.HasSuffix(u.Host, ":") {
		return false
	}
	if port := u.Port(); port != "" {
		n, err := strconv.ParseUint(port, 10, 16)
		return err == nil && n != 0
	}
	return true
}
