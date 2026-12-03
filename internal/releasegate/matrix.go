package releasegate

import (
	"slices"
	"strings"
)

// Target is one entry of the release build matrix.
type Target struct {
	Name   string
	GOOS   string
	GOARCH string
}

// Targets mirrors the build job's matrix in .github/workflows/release.yml; a
// test fails when the two differ.
var Targets = []Target{
	{Name: "linux-amd64", GOOS: "linux", GOARCH: "amd64"},
	{Name: "linux-arm64", GOOS: "linux", GOARCH: "arm64"},
	{Name: "darwin-arm64", GOOS: "darwin", GOARCH: "arm64"},
	{Name: "darwin-amd64", GOOS: "darwin", GOARCH: "amd64"},
	{Name: "windows-amd64", GOOS: "windows", GOARCH: "amd64"},
}

const checksumsFile = "checksums.txt"

// Archive is the release archive name the build job produces.
func (t Target) Archive() string {
	if t.GOOS == "windows" {
		return "bz-" + t.Name + ".zip"
	}
	return "bz-" + t.Name + ".tar.gz"
}

// Archives lists the archive names, sorted bytewise.
func Archives() []string {
	names := make([]string, 0, len(Targets))
	for _, t := range Targets {
		names = append(names, t.Archive())
	}
	slices.Sort(names)
	return names
}

// ExpectedAssets lists every release asset in the order the workflow's
// shell globs produce: *.tar.gz, *.zip, *.sha256, then checksums.txt.
func ExpectedAssets() []string {
	archives := Archives()
	var assets []string
	for _, suffix := range []string{".tar.gz", ".zip"} {
		for _, a := range archives {
			if strings.HasSuffix(a, suffix) {
				assets = append(assets, a)
			}
		}
	}
	for _, a := range archives {
		assets = append(assets, a+".sha256")
	}
	return append(assets, checksumsFile)
}
