package registry

import (
	"context"
	"net/http"
	"strings"
	"time"
)

// MarkerFile is the optional file at the root of a registry that Bazel's
// IndexRegistry reads for the registry's own settings. A registry works
// without it, so its absence never means the registry is down.
const MarkerFile = "bazel_registry.json"

// ProbeResult is the outcome of Probe.
type ProbeResult struct {
	// Elapsed is the time the last request took, including a GET retry.
	Elapsed time.Duration
	// StatusCode is the HTTP status of the last answer; 0 when none arrived.
	StatusCode int
	// Reachable reports that the registry answered in a way that does not
	// show it down: 200, 403 (some servers deny reads of this one file) or
	// 404 (the marker file is optional). 401, other 4xx and 5xx are not.
	Reachable bool
	// MarkerMissing reports a reachable registry that answered 404 for
	// MarkerFile. It is informational.
	MarkerMissing bool
	// Err is the transport error when no answer arrived. It may carry the
	// request URL; redact it before showing it.
	Err error
	// RequestErr is set instead of Err when the request could not be built,
	// for example because the URL is malformed. It may carry the URL too.
	RequestErr error
}

// Probe checks that the HTTP registry at baseURL (no trailing slash needed)
// answers. It asks for MarkerFile with HEAD and retries with GET when the
// server answers 405, using the registry client and its redirect policy.
// redirectHelp names where the caller's registry URL is set, for a refused
// redirect.
func Probe(ctx context.Context, baseURL, redirectHelp string, timeout time.Duration) ProbeResult {
	client := NewHTTPClient(redirectHelp)
	if timeout > 0 {
		client.Timeout = timeout
	}
	target := strings.TrimSuffix(baseURL, "/") + "/" + MarkerFile

	var res ProbeResult
	for _, method := range []string{http.MethodHead, http.MethodGet} {
		req, err := http.NewRequestWithContext(ctx, method, target, nil)
		if err != nil {
			res.RequestErr = err
			return res
		}
		start := time.Now()
		resp, err := client.Do(req)
		res.Elapsed = time.Since(start)
		if err != nil {
			res.Err = err
			return res
		}
		_ = resp.Body.Close()
		res.StatusCode = resp.StatusCode
		if resp.StatusCode != http.StatusMethodNotAllowed {
			break
		}
	}

	switch res.StatusCode {
	case http.StatusOK, http.StatusForbidden:
		res.Reachable = true
	case http.StatusNotFound:
		res.Reachable, res.MarkerMissing = true, true
	}
	return res
}
