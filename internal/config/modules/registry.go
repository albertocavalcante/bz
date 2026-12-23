package modules

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"go.starlark.net/starlark"
	"go.starlark.net/syntax"

	"github.com/albertocavalcante/bz/internal/bzconfig"
	"github.com/albertocavalcante/bz/internal/httpclient"
	bzstarlark "github.com/albertocavalcante/bz/internal/starlark"
	"github.com/albertocavalcante/bz/internal/starlark/value"
)

// RegistryType identifies the registry backend type.
const (
	RegistryTypeHTTP    = "http"
	RegistryTypeFile    = "file"
	RegistryTypeGit     = "git"
	RegistryTypeHTTPPut = "http_put"
)

// RegistryValue represents a registry configuration in Starlark.
type RegistryValue struct {
	value.Base
	value.AttrAccessor

	// Kind is the registry type: "http", "file", "git", or "http_put".
	Kind string

	// URL is the registry URL (for http, git, http_put) or path (for file).
	URL string

	// Branch is the git branch (for git registries).
	Branch string

	// Auth is the authentication configuration (for http_put registries).
	Auth *AuthValue
}

// Ensure RegistryValue implements the required interfaces.
var (
	_ starlark.Value    = (*RegistryValue)(nil)
	_ starlark.HasAttrs = (*RegistryValue)(nil)
)

// String returns a string representation of the registry value.
func (r *RegistryValue) String() string {
	switch r.Kind {
	case RegistryTypeHTTP:
		return fmt.Sprintf("registry.http(%q)", r.URL)
	case RegistryTypeFile:
		return fmt.Sprintf("registry.file(%q)", r.URL)
	case RegistryTypeGit:
		if r.Branch != "" {
			return fmt.Sprintf("registry.git(url=%q, branch=%q)", r.URL, r.Branch)
		}
		return fmt.Sprintf("registry.git(url=%q)", r.URL)
	case RegistryTypeHTTPPut:
		if r.Auth != nil {
			return fmt.Sprintf("registry.http_put(url=%q, auth=%s)", r.URL, r.Auth.String())
		}
		return fmt.Sprintf("registry.http_put(url=%q)", r.URL)
	default:
		return "registry"
	}
}

// newRegistryValue creates a new RegistryValue with common initialization.
func newRegistryValue(regType, url string) *RegistryValue {
	r := &RegistryValue{
		Base: value.NewBase("registry"),
		Kind: regType,
		URL:  url,
	}
	r.AttrAccessor = value.NewAttrAccessor()
	r.Set("type", starlark.String(regType))
	r.Set("url", starlark.String(url))
	return r
}

// registryHTTP creates a registry.http configuration.
func registryHTTP(_ *starlark.Thread, _ *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
	u := value.NewUnpacker("registry.http", args, kwargs)

	var url string
	if err := u.Required("url", &url); err != nil {
		return nil, err
	}
	if err := u.Validate(); err != nil {
		return nil, err
	}

	url, err := checkHTTPRegistryURL("registry.http", url)
	if err != nil {
		return nil, err
	}

	return newRegistryValue(RegistryTypeHTTP, url), nil
}

// checkHTTPRegistryURL applies the rule --registry, BZ_REGISTRY and the TOML
// registry key use to an http:// or https:// registry URL taken from the call
// to builtin, so a bad URL fails when the config loads, with the same message,
// instead of when a sync sends its first request. The error shows the URL
// without credentials, query or fragment. It returns the normalized URL.
func checkHTTPRegistryURL(builtin, raw string) (string, error) {
	normalized, err := bzconfig.NormalizeRegistry(builtin, raw)
	if err != nil {
		return "", err
	}
	if !strings.HasPrefix(normalized, "https://") && !strings.HasPrefix(normalized, "http://") {
		return "", fmt.Errorf("%s: %s is not an http:// or https:// URL; use registry.file for a local registry",
			builtin, httpclient.DisplayURL(normalized))
	}
	return normalized, nil
}

// registryFile creates a registry.file configuration.
func registryFile(thread *starlark.Thread, _ *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
	u := value.NewUnpacker("registry.file", args, kwargs)

	var path string
	if err := u.Required("path", &path); err != nil {
		return nil, err
	}
	if err := u.Validate(); err != nil {
		return nil, err
	}

	// For file registries, we store the path in the URL field
	resolved, err := resolveRegistryPath(thread, path)
	if err != nil {
		return nil, err
	}
	return newRegistryValue(RegistryTypeFile, resolved), nil
}

// resolveRegistryPath expands a leading ~ and anchors relative paths at the
// directory of the config file that calls registry.file, so the result does
// not depend on the working directory.
func resolveRegistryPath(thread *starlark.Thread, path string) (string, error) {
	if path == "~" || strings.HasPrefix(path, "~/") {
		home, err := os.UserHomeDir()
		if err != nil {
			return "", bzstarlark.WithHelp(
				fmt.Errorf("registry.file: cannot expand ~ in %q: %w", path, err),
				"set HOME or write an absolute path",
			)
		}
		path = filepath.Join(home, path[1:])
	}
	if filepath.IsAbs(path) {
		return path, nil
	}
	if caller := callerPosition(thread); filepath.IsAbs(caller.Filename()) {
		return filepath.Join(filepath.Dir(caller.Filename()), path), nil
	}
	return path, nil
}

// callerPosition is the source position of the call to the running builtin.
func callerPosition(thread *starlark.Thread) syntax.Position {
	if thread.CallStackDepth() < 2 {
		return syntax.Position{}
	}
	return thread.CallFrame(1).Pos
}

// registryGit creates a registry.git configuration.
func registryGit(_ *starlark.Thread, _ *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
	u := value.NewUnpacker("registry.git", args, kwargs)

	var url, branch, ref string
	if err := u.Required("url", &url); err != nil {
		return nil, err
	}
	if err := u.Optional("branch", &branch, ""); err != nil {
		return nil, err
	}
	if err := u.Optional("ref", &ref, ""); err != nil {
		return nil, err
	}
	if err := u.Validate(); err != nil {
		return nil, err
	}

	if ref != "" {
		return nil, errors.New("registry.git: ref is not supported: bz publishes to a branch, so use branch = with a branch name")
	}

	r := newRegistryValue(RegistryTypeGit, url)
	r.Branch = branch
	if branch != "" {
		r.Set("branch", starlark.String(branch))
	}
	return r, nil
}

// registryHTTPPut creates a registry.http_put configuration.
func registryHTTPPut(_ *starlark.Thread, _ *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
	u := value.NewUnpacker("registry.http_put", args, kwargs)

	var url string
	var authVal starlark.Value
	if err := u.Required("url", &url); err != nil {
		return nil, err
	}
	if err := u.Optional("auth", &authVal, starlark.None); err != nil {
		return nil, err
	}
	if err := u.Validate(); err != nil {
		return nil, err
	}

	url, err := checkHTTPRegistryURL("registry.http_put", url)
	if err != nil {
		return nil, err
	}

	r := newRegistryValue(RegistryTypeHTTPPut, url)

	// Validate auth if provided
	if authVal != nil && authVal != starlark.None {
		auth, ok := authVal.(*AuthValue)
		if !ok {
			return nil, fmt.Errorf("registry.http_put: auth must be an auth value, got %s", authVal.Type())
		}
		r.Auth = auth
		r.Set("auth", auth)
	}

	return r, nil
}

// RegistryModule returns the registry Starlark module.
func RegistryModule() starlark.StringDict {
	return starlark.StringDict{
		"http":     starlark.NewBuiltin("registry.http", registryHTTP),
		"file":     starlark.NewBuiltin("registry.file", registryFile),
		"git":      starlark.NewBuiltin("registry.git", registryGit),
		"http_put": starlark.NewBuiltin("registry.http_put", registryHTTPPut),
	}
}
