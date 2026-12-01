package registry

import (
	"errors"
	"runtime"
	"testing"
)

func TestFileURLPath(t *testing.T) {
	t.Parallel()
	const abs = "help: write file:///absolute/path"
	tests := []struct {
		name    string
		url     string
		windows bool
		want    string
		wantErr string
	}{
		{name: "unix path", url: "file:///path/to/registry", want: "/path/to/registry"},
		{name: "localhost host", url: "file://localhost/path/to/registry", want: "/path/to/registry"},
		{name: "percent-decoded", url: "file:///my%20registry/a%25b", want: "/my registry/a%b"},
		{name: "drive path on unix is an ordinary path", url: "file:///C:/reg", want: "/C:/reg"},
		{name: "drive path on windows", url: "file:///C:/reg", windows: true, want: `C:\reg`},
		{name: "lowercase drive with nested dirs", url: "file:///d:/a/b%20c", windows: true, want: `d:\a\b c`},
		{name: "unc share on windows", url: "file://server/share/reg", windows: true, want: `\\server\share\reg`},
		{name: "localhost on windows keeps the drive", url: "file://localhost/C:/reg", windows: true, want: `C:\reg`},
		{name: "bare drive on windows", url: "file:///C:", windows: true, want: `C:\`},
		{name: "bare drive with slash on windows", url: "file:///c:/", windows: true, want: `c:\`},
		{name: "plain path on windows", url: "file:///reg", windows: true, want: "/reg"},
		{
			name: "host on unix", url: "file://server/share",
			wantErr: "file URL \"file://server/share\": host \"server\" is not supported on this platform\nhelp: write file:///absolute/path, with three slashes and no host",
		},
		{
			name: "single-letter host on windows", url: "file://C:/x", windows: true,
			wantErr: "file URL \"file://C:/x\": host \"C\" looks like a drive letter, not a server\nhelp: write file:///C:/path for a drive, or file://server/share/path for a share",
		},
		{
			name: "port on an empty host", url: "file://:80/x",
			wantErr: "file URL \"file://:80/x\": a file URL cannot have a port\nhelp: write file:///absolute/path",
		},
		{
			name: "unc without share", url: "file://server/", windows: true,
			wantErr: "file URL \"file://server/\": a UNC file URL needs a share\nhelp: write file://server/share/dir",
		},
		{
			name: "relative path", url: "file://relative/path",
			wantErr: "file URL \"file://relative/path\": host \"relative\" is not supported on this platform\nhelp: write file:///absolute/path, with three slashes and no host",
		},
		{name: "no path", url: "file://", wantErr: "file URL \"file://\": missing path\n" + abs},
		{
			name: "fragment", url: "file:///a#b",
			wantErr: "file URL \"file:///a#b\": a file URL cannot have a query or fragment\nhelp: percent-encode '?' as %3F and '#' as %23 in the path",
		},
		{
			name: "query", url: "file:///a?b",
			wantErr: "file URL \"file:///a?b\": a file URL cannot have a query or fragment\nhelp: percent-encode '?' as %3F and '#' as %23 in the path",
		},
		{
			name: "control character", url: "file:///a%0Ab",
			wantErr: "file URL \"file:///a%0Ab\": the path contains a control character\nhelp: remove it from the path",
		},
		{
			name: "bad escape", url: "file:///a%zz",
			wantErr: "file URL \"file:///a%zz\": not a valid URL\nhelp: write file:///absolute/path and percent-encode special characters",
		},
		{
			name: "credentials are redacted", url: "file://user:pw@host/a",
			wantErr: "file URL \"file://xxxxx@host/a\": a file URL cannot have credentials\nhelp: write file:///absolute/path",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			got, err := fileURLPath(tt.url, tt.windows)
			if tt.wantErr != "" {
				if err == nil || err.Error() != tt.wantErr {
					t.Fatalf("fileURLPath(%q) error = %v, want %q", tt.url, err, tt.wantErr)
				}
				return
			}
			if err != nil || got != tt.want {
				t.Fatalf("fileURLPath(%q) = %q, %v, want %q", tt.url, got, err, tt.want)
			}
		})
	}
}

func TestNew_FileURLErrorsWrapInvalidRegistry(t *testing.T) {
	t.Parallel()
	_, err := New("file:///a#b")
	if !errors.Is(err, ErrInvalidRegistry) {
		t.Fatalf("New() error = %v, want ErrInvalidRegistry", err)
	}
	want := "invalid registry: file URL \"file:///a#b\": a file URL cannot have a query or fragment\nhelp: percent-encode '?' as %3F and '#' as %23 in the path"
	if err.Error() != want {
		t.Errorf("New() error = %q, want %q", err.Error(), want)
	}
}

func TestNew_FileURLIsDecoded(t *testing.T) {
	t.Parallel()
	if runtime.GOOS == "windows" {
		t.Skip("path form differs on Windows; covered by TestFileURLPath")
	}
	reg, err := New("file:///tmp/my%20registry")
	if err != nil {
		t.Fatal(err)
	}
	if got := reg.(*FileRegistry).root; got != "/tmp/my registry" {
		t.Errorf("root = %q, want %q", got, "/tmp/my registry")
	}
}
