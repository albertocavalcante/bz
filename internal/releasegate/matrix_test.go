package releasegate

import (
	"slices"
	"testing"
)

func TestExpectedAssets(t *testing.T) {
	want := []string{
		"bz-darwin-amd64.tar.gz", "bz-darwin-arm64.tar.gz", "bz-linux-amd64.tar.gz", "bz-linux-arm64.tar.gz",
		"bz-windows-amd64.zip",
		"bz-darwin-amd64.tar.gz.sha256", "bz-darwin-arm64.tar.gz.sha256", "bz-linux-amd64.tar.gz.sha256",
		"bz-linux-arm64.tar.gz.sha256", "bz-windows-amd64.zip.sha256",
		"checksums.txt",
	}
	if got := ExpectedAssets(); !slices.Equal(got, want) {
		t.Errorf("ExpectedAssets() = %v, want %v", got, want)
	}
}

func TestArchiveNames(t *testing.T) {
	for _, tc := range []struct {
		target Target
		want   string
	}{
		{Target{Name: "linux-amd64", GOOS: "linux"}, "bz-linux-amd64.tar.gz"},
		{Target{Name: "darwin-arm64", GOOS: "darwin"}, "bz-darwin-arm64.tar.gz"},
		{Target{Name: "windows-amd64", GOOS: "windows"}, "bz-windows-amd64.zip"},
	} {
		if got := tc.target.Archive(); got != tc.want {
			t.Errorf("Archive() = %q, want %q", got, tc.want)
		}
	}
}
