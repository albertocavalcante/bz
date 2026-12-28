// Package testenv gives test binaries a process environment free of the
// developer's own configuration.
package testenv

import (
	"context"
	"fmt"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

// Isolate unsets every BZ_* variable and points the home and config/cache
// directory variables at a fresh temporary directory. Call it from
// TestMain; restore undoes both and removes the directory.
func Isolate() (dir string, restore func(), err error) {
	dir, err = os.MkdirTemp("", "bz-test-home-")
	if err != nil {
		return "", nil, err
	}
	saved := map[string]*string{}
	set := func(name string, value *string) {
		if _, done := saved[name]; !done {
			if old, ok := os.LookupEnv(name); ok {
				saved[name] = &old
			} else {
				saved[name] = nil
			}
		}
		if value == nil {
			_ = os.Unsetenv(name)
		} else {
			_ = os.Setenv(name, *value)
		}
	}
	for _, kv := range os.Environ() {
		if name, _, _ := strings.Cut(kv, "="); strings.HasPrefix(name, "BZ_") {
			set(name, nil)
		}
	}
	for name, sub := range map[string]string{
		"HOME": "", "USERPROFILE": "", // os.UserHomeDir on Unix and Windows
		"XDG_CONFIG_HOME": "config", "XDG_CACHE_HOME": "cache",
		"AppData": "appdata", "LocalAppData": "localappdata",
	} {
		v := filepath.Join(dir, sub)
		set(name, &v)
	}
	return dir, func() {
		for name, old := range saved {
			if old == nil {
				_ = os.Unsetenv(name)
			} else {
				_ = os.Setenv(name, *old)
			}
		}
		_ = os.RemoveAll(dir)
	}, nil
}

// BlockExternalNetwork makes http.DefaultTransport refuse every connection
// except to loopback addresses and "localhost", and drops its proxy
// configuration, so a test that reaches the internet fails at once with a clear
// error instead of passing or hanging on a live service. bz's HTTP clients
// start from a copy of http.DefaultTransport (see httpclient.Transport), so
// the guard covers them. The returned function restores the transport.
func BlockExternalNetwork() (restore func()) {
	prev := http.DefaultTransport
	base, ok := prev.(*http.Transport)
	if !ok {
		return func() {}
	}
	guarded := base.Clone()
	guarded.Proxy = nil
	var dialer net.Dialer
	guarded.DialContext = func(ctx context.Context, network, addr string) (net.Conn, error) {
		host, _, err := net.SplitHostPort(addr)
		if err != nil {
			host = addr
		}
		if ip := net.ParseIP(host); host != "localhost" && (ip == nil || !ip.IsLoopback()) {
			return nil, fmt.Errorf("test network guard: connection to %s refused; tests may only reach loopback (use httptest or a local registry)", addr)
		}
		return dialer.DialContext(ctx, network, addr)
	}
	http.DefaultTransport = guarded
	return func() { http.DefaultTransport = prev }
}

// Run is a TestMain body (m is the *testing.M): it isolates the
// environment, applies each setup to the temporary home directory and runs
// the tests. Each setup returns its own undo, run in reverse order.
func Run(m interface{ Run() int }, setups ...func(home string) (undo func())) int {
	dir, restore, err := Isolate()
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	defer restore()
	defer BlockExternalNetwork()()
	var undos []func()
	// Registered before the setups run, so a panicking setup still undoes
	// the ones before it.
	defer func() {
		for _, undo := range slices.Backward(undos) {
			undo()
		}
	}()
	for _, setup := range setups {
		undos = append(undos, setup(dir))
	}
	return m.Run()
}
