package registry

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/albertocavalcante/bz/internal/httpclient"
)

// NetworkError provides helpful error messages for network failures.
// It includes suggestions for how to resolve the issue.
type NetworkError struct {
	// Operation describes what was being attempted.
	Operation string

	// URL is the registry URL that was being accessed.
	URL string

	// Err is the underlying error.
	Err error

	// Suggestions are helpful hints for resolving the issue.
	Suggestions []string

	// Note explains the failure, such as where the registry was set.
	Note string
}

// Error returns a short error message for programmatic use.
func (e *NetworkError) Error() string {
	return fmt.Sprintf("%s: %s: %v", e.Operation, httpclient.DisplayURL(e.URL), e.Err)
}

// Unwrap returns the underlying error for errors.Is/As support.
func (e *NetworkError) Unwrap() error {
	return e.Err
}

// Help renders the registry and the suggestions as indented lines for the
// command-line error layout: "  registry: <url>" then one "  help:" line per
// suggestion, continuation lines indented under it.
func (e *NetworkError) Help() string {
	var sb strings.Builder
	if e.URL != "" {
		sb.WriteString("  registry: " + httpclient.DisplayURL(e.URL) + "\n")
	}
	if e.Note != "" {
		sb.WriteString("  note: " + e.Note + "\n")
	}
	for _, suggestion := range e.Suggestions {
		first, rest, _ := strings.Cut(suggestion, "\n")
		sb.WriteString("  help: " + first + "\n")
		for line := range strings.SplitSeq(rest, "\n") {
			if line = strings.TrimSpace(line); line != "" {
				sb.WriteString("        " + line + "\n")
			}
		}
	}
	return sb.String()
}

// NewOfflineCacheMissError creates a NetworkError for when a module
// is not found in cache during offline mode.
func NewOfflineCacheMissError(module, registryURL string) *NetworkError {
	return &NetworkError{
		Operation: fmt.Sprintf("You are in offline mode but '%s' is not cached.", module),
		URL:       registryURL,
		Err:       ErrModuleNotFound,
		Suggestions: []string{
			fmt.Sprintf("cache the module first (on a connected machine):\n       bz cache download %s", module),
			fmt.Sprintf("use a local registry:\n       bz --registry=file:///path/to/registry mod info %s", module),
			fmt.Sprintf("allow the network for this run:\n       bz --offline=false mod info %s", module),
		},
	}
}

// ErrOfflineListing reports that a registry's modules cannot be listed without
// the network.
var ErrOfflineListing = errors.New("module listing needs the network")

// NewOfflineListingError creates a NetworkError for listing a registry's
// modules (bz mod search) in offline mode, where no cache holds a listing.
func NewOfflineListingError(registryURL string) *NetworkError {
	// The default registry has no listing even online, so going online would
	// only end in "cannot search".
	online := "rerun with --offline=false to allow the network"
	if registryURL == DefaultBCR {
		online = "browse https://registry.bazel.build to find a module, then use `bz mod info <module>`"
	}
	return &NetworkError{
		Operation: "You are in offline mode and listing a registry's modules needs the network.",
		URL:       registryURL,
		Err:       ErrOfflineListing,
		Suggestions: []string{
			"search a local registry:\n       bz --registry=/path/to/registry mod search <query>",
			online,
		},
	}
}

// NewOfflineVersionMissError creates a NetworkError for when a specific
// version is not found in cache during offline mode.
func NewOfflineVersionMissError(module, version, registryURL string) *NetworkError {
	return &NetworkError{
		Operation: fmt.Sprintf("You are in offline mode but '%s@%s' is not cached.", module, version),
		URL:       registryURL,
		Err:       ErrVersionNotFound,
		Suggestions: []string{
			fmt.Sprintf("cache the module first (on a connected machine):\n       bz cache download %s@%s", module, version),
			fmt.Sprintf("use a local registry:\n       bz --registry=file:///path/to/registry mod info %s", module),
			fmt.Sprintf("allow the network for this run:\n       bz --offline=false mod info %s", module),
		},
	}
}

// NetworkAwareRegistry wraps a registry and respects network settings.
// It reads only the cache in offline mode and the network otherwise.
type NetworkAwareRegistry struct {
	// inner is the underlying network registry.
	inner Registry

	// cache is the local cache registry.
	cache Registry

	// offline reads only the cache and fails on a miss.
	offline bool

	// source says where an explicit registry was set; bz's cache is never
	// read for it, so a miss does not suggest filling the cache.
	source string
}

// WithSource marks the registry as explicitly chosen by source, which a miss
// in offline mode names.
func (r *NetworkAwareRegistry) WithSource(source string) *NetworkAwareRegistry {
	r.source = source
	return r
}

// miss adapts a cache-miss error to an explicit registry: it names the source
// and drops the suggestion to run `bz cache download`, which cannot help
// because the cache is not read for such a registry.
func (r *NetworkAwareRegistry) miss(err *NetworkError) *NetworkError {
	if r.source == "" {
		return err
	}
	err.Note = fmt.Sprintf("the registry %s is set by %s, and bz's cache is not read for an explicitly chosen registry",
		httpclient.DisplayURL(err.URL), r.source)
	err.Suggestions = err.Suggestions[1:]
	return err
}

// NewNetworkAware creates a network-aware registry that respects network settings.
//
// Parameters:
//   - inner: The underlying network registry (typically HTTP/HTTPS).
//   - cache: A local cache registry (can be nil if no cache is available).
//   - offline: When true, only the cache is read and a miss is an error that says
//     how to fetch the module. When false the network is used.
func NewNetworkAware(inner, cache Registry, offline bool) *NetworkAwareRegistry {
	return &NetworkAwareRegistry{
		inner:   inner,
		cache:   cache,
		offline: offline,
	}
}

func withNetworkPolicy[T any](
	r *NetworkAwareRegistry,
	offline func() (T, error),
	online func() (T, error),
) (T, error) {
	if r.offline {
		return offline()
	}
	return online()
}

func (r *NetworkAwareRegistry) sourceGetter(reg Registry) SourceGetter {
	sg, ok := reg.(SourceGetter)
	if !ok {
		return nil
	}
	return sg
}

// GetMetadata fetches the metadata for a module, respecting network mode.
func (r *NetworkAwareRegistry) GetMetadata(ctx context.Context, module string) (*Metadata, error) {
	return withNetworkPolicy(
		r,
		func() (*Metadata, error) {
			if r.cache == nil {
				return nil, r.miss(NewOfflineCacheMissError(module, r.inner.String()))
			}
			meta, err := r.cache.GetMetadata(ctx, module)
			if err != nil {
				if errors.Is(err, ErrModuleNotFound) {
					return nil, r.miss(NewOfflineCacheMissError(module, r.inner.String()))
				}
				return nil, err
			}
			return meta, nil
		},
		func() (*Metadata, error) {
			return r.inner.GetMetadata(ctx, module)
		},
	)
}

// GetModuleBazel fetches the MODULE.bazel content, respecting network mode.
func (r *NetworkAwareRegistry) GetModuleBazel(ctx context.Context, module, version string) ([]byte, error) {
	return withNetworkPolicy(
		r,
		func() ([]byte, error) {
			if r.cache == nil {
				return nil, r.miss(NewOfflineVersionMissError(module, version, r.inner.String()))
			}
			content, err := r.cache.GetModuleBazel(ctx, module, version)
			if err != nil {
				if errors.Is(err, ErrModuleNotFound) || errors.Is(err, ErrVersionNotFound) {
					return nil, r.miss(NewOfflineVersionMissError(module, version, r.inner.String()))
				}
				return nil, err
			}
			return content, nil
		},
		func() ([]byte, error) {
			return r.inner.GetModuleBazel(ctx, module, version)
		},
	)
}

// ListModules lists all modules, respecting network mode.
func (r *NetworkAwareRegistry) ListModules(ctx context.Context) ([]string, error) {
	return withNetworkPolicy(
		r,
		func() ([]string, error) {
			if r.cache == nil {
				return nil, NewOfflineListingError(r.inner.String())
			}
			return r.cache.ListModules(ctx)
		},
		func() ([]string, error) {
			return r.inner.ListModules(ctx)
		},
	)
}

// Type returns the type of the underlying registry.
func (r *NetworkAwareRegistry) Type() string {
	return r.inner.Type()
}

// String returns a human-readable representation of the registry.
func (r *NetworkAwareRegistry) String() string {
	return r.inner.String()
}

// GetSource fetches source.json, respecting network mode.
// Delegates to the inner registry if it implements SourceGetter.
func (r *NetworkAwareRegistry) GetSource(ctx context.Context, module, version string) ([]byte, error) {
	return withNetworkPolicy(
		r,
		func() ([]byte, error) {
			if r.cache == nil {
				return nil, r.miss(NewOfflineVersionMissError(module, version, r.inner.String()))
			}
			sg := r.sourceGetter(r.cache)
			if sg == nil {
				return nil, nil
			}
			data, err := sg.GetSource(ctx, module, version)
			if err != nil {
				return nil, r.miss(NewOfflineVersionMissError(module, version, r.inner.String()))
			}
			return data, nil
		},
		func() ([]byte, error) {
			if sg := r.sourceGetter(r.inner); sg != nil {
				return sg.GetSource(ctx, module, version)
			}
			return nil, nil
		},
	)
}

// Verify NetworkAwareRegistry implements Registry.
var _ Registry = (*NetworkAwareRegistry)(nil)

// Verify NetworkAwareRegistry implements SourceGetter.
var _ SourceGetter = (*NetworkAwareRegistry)(nil)
