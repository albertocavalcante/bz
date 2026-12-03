package releasegate

import (
	"crypto/sha256"
	"encoding/hex"
	"io/fs"
	"testing/fstest"
)

func archiveBody(name string) []byte { return []byte("archive " + name) }

func sumOf(b []byte) string {
	s := sha256.Sum256(b)
	return hex.EncodeToString(s[:])
}

// releaseFS builds a valid release directory. The windows sidecar uses CRLF,
// as the Windows runner writes it.
func releaseFS() fstest.MapFS {
	m := fstest.MapFS{}
	for _, a := range Archives() {
		body := archiveBody(a)
		line := sumOf(body) + "  " + a + "\n"
		if a == "bz-windows-amd64.zip" {
			line = sumOf(body) + "  " + a + "\r\n"
		}
		m[a] = &fstest.MapFile{Data: body}
		m[a+".sha256"] = &fstest.MapFile{Data: []byte(line)}
	}
	return m
}

func withChecksums(m fstest.MapFS) fstest.MapFS {
	sums, err := VerifyChecksums(m)
	if err != nil {
		panic(err)
	}
	m[checksumsFile] = &fstest.MapFile{Data: []byte(sums)}
	return m
}

var _ fs.FS = fstest.MapFS{}
