package cmd

import (
	"encoding/json"
	"testing"

	bzlmodregistry "github.com/albertocavalcante/go-bzlmod/registry"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The source.json excerpts are from https://bcr.bazel.build/modules/<name>/<version>/source.json,
// retrieved on 2026-12-01; only the fields upstreamOf reads are kept.
func TestUpstreamOf(t *testing.T) {
	tests := []struct {
		name    string
		source  string
		want    Upstream
		wantErr string
	}{
		{"zlib@1.3.1.bcr.5 release asset", `{"url":"https://github.com/madler/zlib/releases/download/v1.3.1/zlib-1.3.1.tar.gz"}`,
			Upstream{"GIT", "https://github.com/madler/zlib", "v1.3.1"}, ""},
		{"zlib@1.2.11 tag archive", `{"url":"https://github.com/madler/zlib/archive/refs/tags/v1.2.11.zip"}`,
			Upstream{"GIT", "https://github.com/madler/zlib", "v1.2.11"}, ""},
		{"curl@8.8.0 tag with underscores", `{"url":"https://github.com/curl/curl/releases/download/curl-8_8_0/curl-8.8.0.tar.gz"}`,
			Upstream{"GIT", "https://github.com/curl/curl", "curl-8_8_0"}, ""},
		{"nlohmann_json@3.11.3 asset named differently", `{"url":"https://github.com/nlohmann/json/releases/download/v3.11.3/include.zip"}`,
			Upstream{"GIT", "https://github.com/nlohmann/json", "v3.11.3"}, ""},
		{"boringssl commit archive", `{"url":"https://github.com/google/boringssl/archive/2db0eb3f96a5756298dcd7f9319e56a98585bd10.tar.gz"}`,
			Upstream{}, "the source is pinned to a commit, which bz cannot look up yet"},
		{"bzip2@1.0.8 off GitHub", `{"url":"https://sourceware.org/pub/bzip2/bzip2-1.0.8.tar.gz"}`,
			Upstream{}, "the source is on sourceware.org, not on github.com"},
		{"GitHub mirror of an off-GitHub source", `{"url":"https://sourceware.org/pub/bzip2/bzip2-1.0.8.tar.gz","mirror_urls":["https://github.com/libarchive/bzip2/archive/refs/tags/bzip2-1.0.8.tar.gz"]}`,
			Upstream{"GIT", "https://github.com/libarchive/bzip2", "bzip2-1.0.8"}, ""},
		{"credentials in the URL are dropped", `{"url":"https://user:secret@github.com/madler/zlib/archive/refs/tags/v1.2.11.zip"}`,
			Upstream{"GIT", "https://github.com/madler/zlib", "v1.2.11"}, ""},
		{"GitHub page that is not an archive", `{"url":"https://github.com/madler/zlib/blob/master/README"}`,
			Upstream{}, "the source archive is on GitHub but is not a release asset or tag archive"},
		{"git_repository tag", `{"type":"git_repository","remote":"https://github.com/madler/zlib.git","tag":"v1.3.1"}`,
			Upstream{"GIT", "https://github.com/madler/zlib", "v1.3.1"}, ""},
		{"git_repository commit", `{"type":"git_repository","remote":"https://github.com/madler/zlib.git","commit":"51b7f2abdade71cd9bb0e7a373ef2610ec6f9daf"}`,
			Upstream{}, "the source is pinned to a commit, which bz cannot look up yet"},
		{"local_path", `{"type":"local_path","path":"modules/foo"}`,
			Upstream{}, "a local_path source has no upstream repository bz can query"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var src bzlmodregistry.Source
			require.NoError(t, json.Unmarshal([]byte(tt.source), &src))

			got, err := upstreamOf(&src)

			if tt.wantErr != "" {
				require.EqualError(t, err, tt.wantErr)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, tt.want, got)
		})
	}
}
