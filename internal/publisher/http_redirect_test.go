package publisher

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/albertocavalcante/bz/internal/config/modules"
)

// A redirect target must receive nothing: net/http would forward custom
// headers to any host and Authorization to another port on the same host,
// and would turn a 301-303 PUT into a GET that reports success. The error
// names the target without the token in its query.
func TestHTTPPublisher_DoesNotFollowRedirects(t *testing.T) {
	t.Parallel()
	const secret = "s3cret"
	const basic = "Basic dXNlcjpzM2NyZXQ=" // user:s3cret

	for _, tc := range []struct {
		name     string
		auth     *Auth
		userinfo bool   // put user:s3cret in the base URL
		header   string // header that carries the credential
		value    string
	}{
		{"basic", &Auth{Type: modules.AuthTypeBasic, Username: "user", Password: secret}, false, "Authorization", basic},
		{"bearer token", &Auth{Type: modules.AuthTypeBearerToken, TokenValue: secret}, false, "Authorization", "Bearer " + secret},
		{"custom header", &Auth{Type: modules.AuthTypeHeader, HeaderName: "X-JFrog-Art-Api", HeaderValue: secret}, false, "X-JFrog-Art-Api", secret},
		{"userinfo in URL", nil, true, "Authorization", basic},
		{"bearer token over userinfo", &Auth{Type: modules.AuthTypeBearerToken, TokenValue: secret}, true, "Authorization", "Bearer " + secret},
	} {
		for _, status := range []int{301, 302, 303, 307, 308} {
			t.Run(fmt.Sprintf("%s/%d", tc.name, status), func(t *testing.T) {
				t.Parallel()

				var mu sync.Mutex
				var gotA, gotB []string
				record := func(log *[]string, r *http.Request) {
					mu.Lock()
					defer mu.Unlock()
					*log = append(*log, r.Method+" "+r.URL.Path+" "+r.Header.Get(tc.header))
				}
				b := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					record(&gotB, r)
				}))
				defer b.Close()
				a := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					record(&gotA, r)
					w.Header().Set("Location", b.URL+r.URL.Path+"?token="+secret)
					w.WriteHeader(status)
				}))
				defer a.Close()

				base := a.URL + "/reg"
				if tc.userinfo {
					base = strings.Replace(base, "://", "://user:"+secret+"@", 1)
				}
				pub, err := NewHTTPPublisher(base, tc.auth)
				if err != nil {
					t.Fatalf("NewHTTPPublisher: %v", err)
				}
				defer pub.Close()

				ctx := context.Background()
				_, headErr := pub.Exists(ctx, "rules_go/1.0/MODULE.bazel")
				putErr := pub.Put(ctx, "rules_go/1.0/MODULE.bazel", []byte("x"))

				want := func(method string) string {
					if method == "PUT" && status == http.StatusSeeOther {
						return "PUT " + a.URL + "/reg/rules_go/1.0/MODULE.bazel: HTTP 303" + seeOtherNote
					}
					return fmt.Sprintf("%s %s/reg/rules_go/1.0/MODULE.bazel: redirected (HTTP %d) to %s/reg/rules_go/1.0/MODULE.bazel",
						method, a.URL, status, b.URL) + redirectNote
				}
				for _, c := range []struct {
					method string
					err    error
				}{{"HEAD", headErr}, {"PUT", putErr}} {
					if c.err == nil || c.err.Error() != want(c.method) {
						t.Errorf("%s error:\n got: %v\nwant: %s", c.method, c.err, want(c.method))
					}
				}

				mu.Lock()
				defer mu.Unlock()
				wantA := []string{
					"HEAD /reg/rules_go/1.0/MODULE.bazel " + tc.value,
					"MKCOL /reg/rules_go " + tc.value,
					"MKCOL /reg/rules_go/1.0 " + tc.value,
					"PUT /reg/rules_go/1.0/MODULE.bazel " + tc.value,
				}
				if !slices.Equal(gotA, wantA) {
					t.Errorf("configured server received:\n%s\nwant:\n%s", strings.Join(gotA, "\n"), strings.Join(wantA, "\n"))
				}
				if len(gotB) != 0 {
					t.Errorf("redirect target received %d request(s):\n%s", len(gotB), strings.Join(gotB, "\n"))
				}
			})
		}
	}
}

const (
	redirectNote = "\nnote: bz does not follow redirects when publishing, so credentials reach only the configured URL" +
		"\nhelp: if that server should receive the upload, point registry.http_put(url = ...) at it"
	seeOtherNote = "\nnote: the server may have stored the upload, but bz does not follow redirects and cannot confirm it; " +
		"a later sync may skip this version, since it checks only whether MODULE.bazel exists" +
		"\nhelp: make the server answer PUT with a 2xx status, such as 201 Created"
)

// Every 3xx reaches the publisher's own diagnostic. Its target is shown only
// when it is an http(s) URL, as printable ASCII and without the userinfo,
// query or fragment that can carry a token.
func TestHTTPPublisher_StatusErrors(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name     string
		status   int
		location string
		want     string // %s is the server URL
	}{
		{"username-only userinfo", 307, "https://ghp_TOKEN@other.example.com/x", "PUT %s/m/a.json: redirected (HTTP 307) to https://other.example.com/x" + redirectNote},
		{"fragment", 307, "https://other.example.com/x#TOKEN", "PUT %s/m/a.json: redirected (HTTP 307) to https://other.example.com/x" + redirectNote},
		{"relative", 308, "/elsewhere/a.json?sig=TOKEN", "PUT %s/m/a.json: redirected (HTTP 308) to %[1]s/elsewhere/a.json" + redirectNote},
		{"control characters", 307, "https://ex\u009bample.com/p\u202e", "PUT %s/m/a.json: redirected (HTTP 307) to https://ex%%C2%%9Bample.com/p%%E2%%80%%AE" + redirectNote},
		{"opaque", 307, "https:\u009b\u202eTOKEN", "PUT %s/m/a.json: HTTP 307"},
		{"not http", 307, "ftp://other.example.com/x", "PUT %s/m/a.json: HTTP 307"},
		{"malformed", 307, "https://us er:pw@other.example.com/x?sig=TOKEN", "PUT %s/m/a.json: HTTP 307"},
		{"no Location", 302, "", "PUT %s/m/a.json: HTTP 302"},
		{"see other", 303, "https://other.example.com/x", "PUT %s/m/a.json: HTTP 303" + seeOtherNote},
		{"multiple choices with Location", 300, "/elsewhere", "PUT %s/m/a.json: HTTP 300"},
		{"not modified with Location", 304, "/elsewhere", "PUT %s/m/a.json: HTTP 304"},
		{"error with Location", 500, "/elsewhere", "PUT %s/m/a.json: HTTP 500"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != http.MethodPut {
					w.WriteHeader(http.StatusMethodNotAllowed)
					return
				}
				if tc.location != "" {
					w.Header()["Location"] = []string{tc.location}
				}
				w.WriteHeader(tc.status)
			}))
			defer srv.Close()
			pub, err := NewHTTPPublisher(srv.URL, nil)
			if err != nil {
				t.Fatalf("NewHTTPPublisher: %v", err)
			}
			defer pub.Close()

			err = pub.Put(context.Background(), "m/a.json", []byte("x"))
			if want := fmt.Sprintf(tc.want, srv.URL); err == nil || err.Error() != want {
				t.Errorf("Put error:\n got: %v\nwant: %s", err, want)
			}
		})
	}
}
