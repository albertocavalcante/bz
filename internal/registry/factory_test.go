package registry

import (
	"strings"
	"testing"
)

func TestNew(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name         string
		url          string
		expectedType string
		wantErr      bool
	}{
		{
			name:         "https URL",
			url:          "https://bcr.bazel.build",
			expectedType: TypeHTTPS,
		},
		{
			name:         "http URL",
			url:          "http://example.com/registry",
			expectedType: TypeHTTP,
		},
		{
			name:         "file URL",
			url:          "file:///path/to/registry",
			expectedType: TypeFile,
		},
		{
			name:         "absolute path (unix)",
			url:          "/path/to/registry",
			expectedType: TypeFile,
		},
		// Windows absolute paths
		{
			name:         "windows path with backslash",
			url:          `C:\path\to\registry`,
			expectedType: TypeFile,
		},
		{
			name:         "windows path with forward slash",
			url:          "C:/path/to/registry",
			expectedType: TypeFile,
		},
		{
			name:         "windows path lowercase drive",
			url:          `d:\registry`,
			expectedType: TypeFile,
		},
		{
			name:         "windows path mixed slashes",
			url:          `E:\path/to/registry`,
			expectedType: TypeFile,
		},
		{
			name:    "empty URL",
			url:     "",
			wantErr: true,
		},
		{
			name:    "invalid scheme",
			url:     "ftp://example.com",
			wantErr: true,
		},
		{
			name:    "relative path",
			url:     "relative/path",
			wantErr: true,
		},
		// Windows relative paths (should NOT match)
		{
			name:    "windows relative path",
			url:     "C:relative",
			wantErr: true,
		},
		{
			name:    "just drive letter",
			url:     "C:",
			wantErr: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			reg, err := New(tt.url)

			if tt.wantErr {
				if err == nil {
					t.Error("New() expected error, got nil")
				}
				return
			}

			if err != nil {
				t.Fatalf("New() error = %v", err)
			}

			if got := reg.Type(); got != tt.expectedType {
				t.Errorf("Type() = %q, want %q", got, tt.expectedType)
			}
		})
	}
}

func TestIsWindowsAbsolutePath(t *testing.T) {
	t.Parallel()
	tests := []struct {
		path string
		want bool
	}{
		// Valid Windows absolute paths
		{`C:\`, true},
		{`C:\path`, true},
		{`C:\path\to\registry`, true},
		{"C:/", true},
		{"C:/path", true},
		{"C:/path/to/registry", true},
		{`D:\registry`, true},
		{"d:/registry", true},
		{`Z:\some\path`, true},
		{`a:\lowercase`, true},
		{`E:\path/mixed/slashes`, true},

		// Invalid - not absolute paths
		{"", false},
		{"C", false},
		{"C:", false},
		{"C:path", false},     // Relative to current dir on C:
		{"C:path/to", false},  // Still relative
		{"/unix/path", false}, // Unix path, not Windows
		{"relative/path", false},
		{"./relative", false},
		{"../parent", false},
		{`\\server\share`, false}, // UNC path - not handled (yet)
		{"1:/invalid", false},     // Invalid drive letter
		{"@:/invalid", false},     // Invalid drive letter
	}

	for _, tt := range tests {
		t.Run(tt.path, func(t *testing.T) {
			t.Parallel()
			got := isWindowsAbsolutePath(tt.path)
			if got != tt.want {
				t.Errorf("isWindowsAbsolutePath(%q) = %v, want %v", tt.path, got, tt.want)
			}
		})
	}
}

func TestNew_FileURLErrorsOmitQueryAndFragment(t *testing.T) {
	t.Parallel()
	for _, in := range []string{
		"file:///x?t=SECRET", "file:///x#SECRET", "file://h/x#SECRET",
		"file://u:p@/x?t=SECRET", "file://?t=SECRET",
	} {
		_, err := New(in)
		if err == nil {
			t.Errorf("New(%q) succeeded, want an error", in)
			continue
		}
		if strings.Contains(err.Error(), "SECRET") {
			t.Errorf("New(%q) error leaks the query or fragment: %v", in, err)
		}
	}
}
