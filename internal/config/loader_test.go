package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/albertocavalcante/bz/internal/starlark/builtins"

	"github.com/albertocavalcante/bz/internal/config/modules"
)

func TestLoaderLoad(t *testing.T) {
	t.Parallel()
	t.Run("complete config file", func(t *testing.T) {
		t.Parallel(
		// Create a temporary config file
		)

		tmpDir := t.TempDir()
		configPath := filepath.Join(tmpDir, "bz.star")

		configContent := `
bcr = registry.http("https://bcr.bazel.build")
local = registry.file("/tmp/registry")

sync.workflow(
    name = "test",
    origin = bcr,
    destination = local,
    modules = ["rules_go"],
)
`
		err := os.WriteFile(configPath, []byte(configContent), 0o644)
		require.NoError(t, err)

		loader := NewLoader()
		cfg, err := loader.Load(configPath)
		require.NoError(t, err)
		require.NotNil(t, cfg)

		// Check workflows
		require.Len(t, cfg.Workflows, 1)
		wf := cfg.Workflows[0]
		assert.Equal(t, "test", wf.Name)
		assert.Equal(t, "http", wf.Origin.Type)
		assert.Equal(t, "https://bcr.bazel.build", wf.Origin.URL)
		assert.Equal(t, "file", wf.Destination.Type)
		assert.Equal(t, "/tmp/registry", wf.Destination.URL)
		assert.Equal(t, []string{"rules_go"}, wf.Modules)
	})

	t.Run("workflow with all options", func(t *testing.T) {
		t.Parallel()
		tmpDir := t.TempDir()
		configPath := filepath.Join(tmpDir, "bz.star")

		configContent := `
bcr = registry.http("https://bcr.bazel.build")
internal = registry.file("/path/to/internal")

sync.workflow(
    name = "mirror-essential",
    description = "Mirror essential modules",
    origin = bcr,
    destination = internal,
    modules = ["rules_go", "bazel_skylib"],
    versions = sync.latest(count = 3),
    transformations = [
        sync.rewrite_source_urls(
            pattern = "https://github.com/(.+)/archive/(.+)",
            replacement = "https://internal/$1/$2",
        ),
        sync.skip_yanked(),
        sync.include_patches(enabled = True),
    ],
)
`
		err := os.WriteFile(configPath, []byte(configContent), 0o644)
		require.NoError(t, err)

		loader := NewLoader()
		cfg, err := loader.Load(configPath)
		require.NoError(t, err)
		require.Len(t, cfg.Workflows, 1)

		wf := cfg.Workflows[0]
		assert.Equal(t, "mirror-essential", wf.Name)
		assert.Equal(t, "Mirror essential modules", wf.Description)
		assert.Equal(t, []string{"rules_go", "bazel_skylib"}, wf.Modules)

		// Check versions
		require.NotNil(t, wf.Versions)
		assert.Equal(t, "latest", wf.Versions.Type)
		assert.Equal(t, 3, wf.Versions.Count)

		// Check transformations
		require.Len(t, wf.Transformations, 3)
		assert.Equal(t, "rewrite_urls", wf.Transformations[0].Type)
		assert.Equal(t, "https://github.com/(.+)/archive/(.+)", wf.Transformations[0].Pattern)
		assert.Equal(t, "https://internal/$1/$2", wf.Transformations[0].Replacement)
		assert.Equal(t, "skip_yanked", wf.Transformations[1].Type)
		assert.Equal(t, "include_patches", wf.Transformations[2].Type)
		assert.True(t, wf.Transformations[2].Enabled)
	})

	t.Run("multiple workflows", func(t *testing.T) {
		t.Parallel()
		tmpDir := t.TempDir()
		configPath := filepath.Join(tmpDir, "bz.star")

		configContent := `
bcr = registry.http("https://bcr.bazel.build")
local = registry.file("/tmp/registry")

sync.workflow(
    name = "workflow1",
    origin = bcr,
    destination = local,
    modules = ["rules_go"],
)

sync.workflow(
    name = "workflow2",
    origin = bcr,
    destination = local,
    modules = ["rules_python"],
)
`
		err := os.WriteFile(configPath, []byte(configContent), 0o644)
		require.NoError(t, err)

		loader := NewLoader()
		cfg, err := loader.Load(configPath)
		require.NoError(t, err)
		require.Len(t, cfg.Workflows, 2)
		assert.Equal(t, "workflow1", cfg.Workflows[0].Name)
		assert.Equal(t, "workflow2", cfg.Workflows[1].Name)
	})

	t.Run("config with all registry types", func(t *testing.T) {
		t.Parallel()
		tmpDir := t.TempDir()
		configPath := filepath.Join(tmpDir, "bz.star")

		configContent := `
http_reg = registry.http("https://bcr.bazel.build")
file_reg = registry.file("/tmp/registry")
git_reg = registry.git(url = "https://github.com/example/registry.git", branch = "main")
http_put_reg = registry.http_put(
    url = "https://registry.example.com",
    auth = auth.bearer_token(env = "REGISTRY_TOKEN"),
)

sync.workflow(
    name = "test",
    origin = http_reg,
    destination = file_reg,
    modules = ["test"],
)
`
		err := os.WriteFile(configPath, []byte(configContent), 0o644)
		require.NoError(t, err)

		loader := NewLoader().WithEnvPolicy(builtins.EnvPolicy{Allowed: []string{"REGISTRY_TOKEN"}})
		cfg, err := loader.Load(configPath)
		require.NoError(t, err)

		require.Len(t, cfg.Workflows, 1)
		assert.Equal(t, "http", cfg.Workflows[0].Origin.Type)
		assert.Equal(t, "file", cfg.Workflows[0].Destination.Type)
	})

	t.Run("git registry as destination", func(t *testing.T) {
		t.Parallel()
		configPath := filepath.Join(t.TempDir(), "bz.star")
		require.NoError(t, os.WriteFile(configPath, []byte(`
src = registry.file("/tmp/registry")
git_reg = registry.git(url = "https://github.com/example/registry.git", branch = "release")

sync.workflow(
    name = "test",
    origin = src,
    destination = git_reg,
    modules = ["test"],
)
`), 0o644))

		cfg, err := NewLoader().Load(configPath)

		require.NoError(t, err)
		require.Len(t, cfg.Workflows, 1)
		dest := cfg.Workflows[0].Destination
		assert.Equal(t, "git", dest.Type)
		assert.Equal(t, "release", dest.Branch)
	})

	t.Run("git registry as origin is rejected", func(t *testing.T) {
		t.Parallel()
		configPath := filepath.Join(t.TempDir(), "bz.star")
		require.NoError(t, os.WriteFile(configPath, []byte(`
git_reg = registry.git(url = "https://github.com/example/registry.git")
local = registry.file("/tmp/registry")

sync.workflow(
    name = "test",
    origin = git_reg,
    destination = local,
    modules = ["test"],
)
`), 0o644))

		_, err := NewLoader().Load(configPath)

		require.Error(t, err)
		assert.True(t, strings.HasSuffix(err.Error(), "sync.workflow \"test\": a registry.git origin cannot be read (bz only publishes to git); "+
			"clone \"https://github.com/example/registry.git\" and use registry.file with the path of the clone as the origin"), err.Error())
	})

	t.Run("git origin error hides credentials and query", func(t *testing.T) {
		t.Parallel()
		configPath := filepath.Join(t.TempDir(), "bz.star")
		require.NoError(t, os.WriteFile(configPath, []byte(`
sync.workflow(
    name = "test",
    origin = registry.git(url = "https://user:s3cret@example.com/reg.git?token=abc#frag"),
    destination = registry.file("/tmp/registry"),
    modules = ["test"],
)
`), 0o644))

		_, err := NewLoader().Load(configPath)

		require.Error(t, err)
		assert.NotContains(t, err.Error(), "s3cret")
		assert.NotContains(t, err.Error(), "token=abc")
		assert.NotContains(t, err.Error(), "frag")
		assert.Contains(t, err.Error(), `clone "https://xxxxx@example.com/reg.git" and use`)
	})

	t.Run("http_put with auth", func(t *testing.T) {
		t.Parallel()
		tmpDir := t.TempDir()
		configPath := filepath.Join(tmpDir, "bz.star")

		configContent := `
bcr = registry.http("https://bcr.bazel.build")
dest = registry.http_put(
    url = "https://registry.example.com",
    auth = auth.basic(username = "user", password = "pass"),
)

sync.workflow(
    name = "test",
    origin = bcr,
    destination = dest,
    modules = ["test"],
)
`
		err := os.WriteFile(configPath, []byte(configContent), 0o644)
		require.NoError(t, err)

		loader := NewLoader()
		cfg, err := loader.Load(configPath)
		require.NoError(t, err)
		require.Len(t, cfg.Workflows, 1)

		dest := cfg.Workflows[0].Destination
		assert.Equal(t, "http_put", dest.Type)
		require.NotNil(t, dest.Auth)
		assert.Equal(t, "basic", dest.Auth.Type)
		assert.Equal(t, "user", dest.Auth.Username)
		assert.Equal(t, "pass", dest.Auth.Password)
	})

	t.Run("file not found", func(t *testing.T) {
		t.Parallel()
		loader := NewLoader()
		_, err := loader.Load("/nonexistent/path/bz.star")
		require.Error(t, err)
		assert.Contains(t, err.Error(), "config file not found")
	})

	t.Run("invalid starlark syntax", func(t *testing.T) {
		t.Parallel()
		tmpDir := t.TempDir()
		configPath := filepath.Join(tmpDir, "bz.star")

		configContent := `
this is not valid starlark
`
		err := os.WriteFile(configPath, []byte(configContent), 0o644)
		require.NoError(t, err)

		loader := NewLoader()
		_, err = loader.Load(configPath)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "executing config file")
	})

	t.Run("version selectors", func(t *testing.T) {
		t.Parallel()
		tests := []struct {
			name         string
			versionCode  string
			expectedType string
			checkFn      func(t *testing.T, v *VersionSelector)
		}{
			{
				name:         "all",
				versionCode:  "versions = sync.all(),",
				expectedType: "all",
				checkFn:      func(t *testing.T, v *VersionSelector) {},
			},
			{
				name:         "range",
				versionCode:  `versions = sync.range(min = "1.0.0", max = "2.0.0"),`,
				expectedType: "range",
				checkFn: func(t *testing.T, v *VersionSelector) {
					assert.Equal(t, "1.0.0", v.MinVer)
					assert.Equal(t, "2.0.0", v.MaxVer)
				},
			},
		}

		for _, tt := range tests {
			t.Run(tt.name, func(t *testing.T) {
				t.Parallel()
				tmpDir := t.TempDir()
				configPath := filepath.Join(tmpDir, "bz.star")

				configContent := `
bcr = registry.http("https://bcr.bazel.build")
local = registry.file("/tmp/registry")

sync.workflow(
    name = "test",
    origin = bcr,
    destination = local,
    modules = ["rules_go"],
    ` + tt.versionCode + `
)
`
				err := os.WriteFile(configPath, []byte(configContent), 0o644)
				require.NoError(t, err)

				loader := NewLoader()
				cfg, err := loader.Load(configPath)
				require.NoError(t, err)
				require.Len(t, cfg.Workflows, 1)
				require.NotNil(t, cfg.Workflows[0].Versions)
				assert.Equal(t, tt.expectedType, cfg.Workflows[0].Versions.Type)
				tt.checkFn(t, cfg.Workflows[0].Versions)
			})
		}
	})
}

func TestLoaderLoadDefault(t *testing.T) {
	t.Parallel()
	t.Run("loads bz.star from working dir", func(t *testing.T) {
		t.Parallel()
		tmpDir := t.TempDir()
		configPath := filepath.Join(tmpDir, "bz.star")

		configContent := `
bcr = registry.http("https://bcr.bazel.build")
local = registry.file("/tmp/registry")

sync.workflow(
    name = "from-bz-star",
    origin = bcr,
    destination = local,
    modules = ["rules_go"],
)
`
		err := os.WriteFile(configPath, []byte(configContent), 0o644)
		require.NoError(t, err)

		loader := &Loader{workingDir: tmpDir}
		cfg, err := loader.LoadDefault()
		require.NoError(t, err)
		require.Len(t, cfg.Workflows, 1)
		assert.Equal(t, "from-bz-star", cfg.Workflows[0].Name)
	})

	t.Run("loads .bz/config.star", func(t *testing.T) {
		t.Parallel()
		tmpDir := t.TempDir()
		bzDir := filepath.Join(tmpDir, ".bz")
		err := os.MkdirAll(bzDir, 0o755)
		require.NoError(t, err)

		configPath := filepath.Join(bzDir, "config.star")
		configContent := `
bcr = registry.http("https://bcr.bazel.build")
local = registry.file("/tmp/registry")

sync.workflow(
    name = "from-bz-config",
    origin = bcr,
    destination = local,
    modules = ["rules_go"],
)
`
		err = os.WriteFile(configPath, []byte(configContent), 0o644)
		require.NoError(t, err)

		loader := &Loader{workingDir: tmpDir}
		cfg, err := loader.LoadDefault()
		require.NoError(t, err)
		require.Len(t, cfg.Workflows, 1)
		assert.Equal(t, "from-bz-config", cfg.Workflows[0].Name)
	})

	t.Run("bz.star takes priority over .bz/config.star", func(t *testing.T) {
		t.Parallel()
		tmpDir := t.TempDir()

		// Create bz.star
		bzStarPath := filepath.Join(tmpDir, "bz.star")
		bzStarContent := `
bcr = registry.http("https://bcr.bazel.build")
local = registry.file("/tmp/registry")

sync.workflow(
    name = "priority-test",
    origin = bcr,
    destination = local,
    modules = ["rules_go"],
)
`
		err := os.WriteFile(bzStarPath, []byte(bzStarContent), 0o644)
		require.NoError(t, err)

		// Create .bz/config.star
		bzDir := filepath.Join(tmpDir, ".bz")
		err = os.MkdirAll(bzDir, 0o755)
		require.NoError(t, err)

		configPath := filepath.Join(bzDir, "config.star")
		configContent := `
bcr = registry.http("https://bcr.bazel.build")
local = registry.file("/tmp/registry")

sync.workflow(
    name = "should-not-load",
    origin = bcr,
    destination = local,
    modules = ["rules_python"],
)
`
		err = os.WriteFile(configPath, []byte(configContent), 0o644)
		require.NoError(t, err)

		loader := &Loader{workingDir: tmpDir}
		cfg, err := loader.LoadDefault()
		require.NoError(t, err)
		require.Len(t, cfg.Workflows, 1)
		assert.Equal(t, "priority-test", cfg.Workflows[0].Name)
	})

	t.Run("no config found", func(t *testing.T) {
		t.Parallel()
		tmpDir := t.TempDir()
		loader := &Loader{workingDir: tmpDir}
		_, err := loader.LoadDefault()
		require.Error(t, err)
		assert.Contains(t, err.Error(), "no config file found")
	})
}

func TestConvertFunctions(t *testing.T) {
	t.Parallel()
	t.Run("RegistryFromValue nil", func(t *testing.T) {
		t.Parallel()
		assert.Nil(t, RegistryFromValue(nil))
	})

	t.Run("AuthFromValue nil", func(t *testing.T) {
		t.Parallel()
		assert.Nil(t, AuthFromValue(nil))
	})

	t.Run("WorkflowFromValue nil", func(t *testing.T) {
		t.Parallel()
		assert.Nil(t, WorkflowFromValue(nil))
	})

	t.Run("VersionSelectorFromValue nil", func(t *testing.T) {
		t.Parallel()
		assert.Nil(t, VersionSelectorFromValue(nil))
	})

	t.Run("TransformFromValue nil", func(t *testing.T) {
		t.Parallel()
		assert.Nil(t, TransformFromValue(nil))
	})

	t.Run("AuthFromValue basic", func(t *testing.T) {
		t.Parallel()
		av := &modules.AuthValue{
			Kind:     "basic",
			Username: "user",
			Password: "pass",
		}
		auth := AuthFromValue(av)
		assert.Equal(t, "basic", auth.Type)
		assert.Equal(t, "user", auth.Username)
		assert.Equal(t, "pass", auth.Password)
	})

	t.Run("AuthFromValue bearer_token", func(t *testing.T) {
		t.Parallel()
		av := &modules.AuthValue{
			Kind:   "bearer_token",
			EnvVar: "TOKEN",
		}
		auth := AuthFromValue(av)
		assert.Equal(t, "bearer_token", auth.Type)
		assert.Equal(t, "TOKEN", auth.EnvVar)
	})

	t.Run("AuthFromValue header", func(t *testing.T) {
		t.Parallel()
		av := &modules.AuthValue{
			Kind:        "header",
			HeaderName:  "X-Custom",
			HeaderValue: "value",
		}
		auth := AuthFromValue(av)
		assert.Equal(t, "header", auth.Type)
		assert.Equal(t, "X-Custom", auth.HeaderName)
		assert.Equal(t, "value", auth.HeaderValue)
	})
}

func TestLoaderLoadDefaultResolvesFromWorkingDir(t *testing.T) {
	t.Parallel()
	t.Run("resolves relative paths from working dir", func(t *testing.T) {
		t.Parallel()
		tmpDir := t.TempDir()
		configPath := filepath.Join(tmpDir, "bz.star")

		configContent := `
bcr = registry.http("https://bcr.bazel.build")
local = registry.file("/tmp/registry")

sync.workflow(
    name = "test",
    origin = bcr,
    destination = local,
    modules = ["rules_go"],
)
`
		err := os.WriteFile(configPath, []byte(configContent), 0o644)
		require.NoError(t, err)

		loader := &Loader{workingDir: tmpDir}
		cfg, err := loader.Load("bz.star")
		require.NoError(t, err)
		require.Len(t, cfg.Workflows, 1)
	})
}

func TestLoader_RemovedConfigDefaultsHasHelp(t *testing.T) {
	t.Parallel()
	configPath := filepath.Join(t.TempDir(), "bz.star")
	require.NoError(t, os.WriteFile(configPath, []byte("x = 1\nconfig.defaults(cache_dir = \"/tmp\")\n"), 0o644))

	_, err := NewLoader().Load(configPath)

	require.EqualError(t, err, "executing config file: "+configPath+":2:1: undefined: config\n  help: config.defaults() was removed; set defaults in .bz.toml")
}

func TestLoader_GlobIsNotAvailable(t *testing.T) {
	t.Parallel()
	configPath := filepath.Join(t.TempDir(), "bz.star")
	require.NoError(t, os.WriteFile(configPath, []byte("mods = glob([\"rules_*\"])\n"), 0o644))

	_, err := NewLoader().Load(configPath)

	require.EqualError(t, err, "executing config file: "+configPath+":1:8: undefined: glob\n  help: glob() was removed; list module names explicitly in modules = [...]")
}

func TestLoader_FailMessageIsEscaped(t *testing.T) {
	t.Parallel()
	configPath := filepath.Join(t.TempDir(), "bz.star")
	require.NoError(t, os.WriteFile(configPath, []byte("fail(\"bad \\x1b[31mred\\x1b[0m\\nnext \\u202e\")\n"), 0o644))

	_, err := NewLoader().Load(configPath)

	require.EqualError(t, err, `executing config file: `+configPath+`:1:5: bad \x1b[31mred\x1b[0m\x0anext \u202e`)
}

func TestLoader_OnlyTheUserConfigMayLoadOutsideItsDirectory(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	shared := filepath.Join(home, "dotfiles")
	require.NoError(t, os.MkdirAll(shared, 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(shared, "lib.star"), []byte("N = \"w\"\n"), 0o644))
	body := "load(\"./lib.star\", \"N\")\nsync.workflow(name = N, origin = registry.http(\"https://bcr.bazel.build\"), destination = registry.file(\"/tmp/r\"), modules = [\"a\"])\n"

	userDir := filepath.Join(home, ".config", "bz")
	require.NoError(t, os.MkdirAll(userDir, 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(userDir, "config.star"), []byte(body), 0o644))
	require.NoError(t, os.Symlink(filepath.Join(shared, "lib.star"), filepath.Join(userDir, "lib.star")))
	cfg, err := NewLoader().Load(filepath.Join(userDir, "config.star"))
	require.NoError(t, err)
	require.Len(t, cfg.Workflows, 1)

	repo := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(repo, "bz.star"), []byte(body), 0o644))
	require.NoError(t, os.Symlink(filepath.Join(shared, "lib.star"), filepath.Join(repo, "lib.star")))
	_, err = NewLoader().Load(filepath.Join(repo, "bz.star"))
	require.EqualError(t, err, "executing config file: "+filepath.Join(repo, "bz.star")+`:1:1: cannot load ./lib.star: load path "./lib.star" leaves the config directory `+repo+"\n  help: loaded files must live inside the directory of the config file, and symlinks there must be relative and stay inside it; move or copy the file there")
}

func TestLoader_EnvIsDeniedUnlessThePolicyAllowsIt(t *testing.T) {
	t.Setenv("BZ_LOADER_TEST_TOKEN", "hunter2")
	configPath := filepath.Join(t.TempDir(), "bz.star")
	require.NoError(t, os.WriteFile(configPath, []byte("token = env(\"BZ_LOADER_TEST_TOKEN\")\nsync.workflow(name = token, origin = registry.http(\"https://bcr.bazel.build\"), destination = registry.file(\"/tmp/r\"), modules = [\"a\"])\n"), 0o644))

	_, err := NewLoader().Load(configPath)
	require.EqualError(t, err, "executing config file: "+configPath+":1:12: env: reading \"BZ_LOADER_TEST_TOKEN\" is not allowed\n"+
		"  help: a bz.star may only read variables listed in the user config; set HOME so bz can find ~/.config/bz/config.toml, then add env_allow = [\"BZ_LOADER_TEST_TOKEN\"] under [starlark]")

	cfg, err := NewLoader().WithEnvPolicy(builtins.EnvPolicy{Allowed: []string{"BZ_LOADER_TEST_TOKEN"}}).Load(configPath)
	require.NoError(t, err)
	assert.Equal(t, "hunter2", cfg.Workflows[0].Name)
}

func TestLoader_RefusesAnEnvAllowlistInsideTheConfigBeingEvaluated(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	const body = "sync.workflow(name = \"w\", origin = registry.http(\"https://bcr.bazel.build\"), destination = registry.file(\"/tmp/r\"), modules = [\"a\"])\n"
	write := func(path, content string) {
		t.Helper()
		require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o755))
		require.NoError(t, os.WriteFile(path, []byte(content), 0o644))
	}
	policy := func(userFile string) builtins.EnvPolicy {
		return builtins.EnvPolicy{Allowed: []string{"TOKEN"}, ConfigFile: userFile}
	}
	refusal := func(userFile, inside string) string {
		return "user config " + userFile + " is inside " + inside + ", which holds the bz.star being evaluated, so its [starlark] env_allow cannot be trusted: a repository could have placed it there\n" +
			"help: keep the user config outside any repository (bz reads $XDG_CONFIG_HOME/bz/config.toml, or ~/.config/bz/config.toml)"
	}

	t.Run("beside the bz.star, from another directory", func(t *testing.T) {
		repo := t.TempDir()
		write(filepath.Join(repo, "MODULE.bazel"), "")
		write(filepath.Join(repo, "bz.star"), body)
		userFile := filepath.Join(repo, ".cfg", "bz", "config.toml")
		write(userFile, "[starlark]\nenv_allow = [\"TOKEN\"]\n")

		_, err := NewLoader().WithEnvPolicy(policy(userFile)).Load(filepath.Join(repo, "bz.star"))

		realRepo, _ := filepath.EvalSymlinks(repo)
		require.EqualError(t, err, refusal(userFile, realRepo))
	})

	t.Run("marker-less repository, bz.star in a subdirectory", func(t *testing.T) {
		repo := t.TempDir()
		write(filepath.Join(repo, "sub", "bz.star"), body)
		userFile := filepath.Join(repo, "sub", ".cfg", "bz", "config.toml")
		write(userFile, "[starlark]\nenv_allow = [\"TOKEN\"]\n")

		_, err := NewLoader().WithEnvPolicy(policy(userFile)).Load(filepath.Join(repo, "sub", "bz.star"))

		realSub, _ := filepath.EvalSymlinks(filepath.Join(repo, "sub"))
		require.EqualError(t, err, refusal(userFile, realSub))
	})

	t.Run("workspace root above the bz.star", func(t *testing.T) {
		repo := t.TempDir()
		write(filepath.Join(repo, "MODULE.bazel"), "")
		write(filepath.Join(repo, "tools", "bz.star"), body)
		userFile := filepath.Join(repo, ".cfg", "bz", "config.toml")
		write(userFile, "[starlark]\nenv_allow = [\"TOKEN\"]\n")

		_, err := NewLoader().WithEnvPolicy(policy(userFile)).Load(filepath.Join(repo, "tools", "bz.star"))

		realRepo, _ := filepath.EvalSymlinks(repo)
		require.EqualError(t, err, refusal(userFile, realRepo))
	})

	t.Run("a user config outside the repository is fine", func(t *testing.T) {
		repo := t.TempDir()
		write(filepath.Join(repo, "MODULE.bazel"), "")
		write(filepath.Join(repo, "bz.star"), body)
		userFile := filepath.Join(home, ".config", "bz", "config.toml")

		_, err := NewLoader().WithEnvPolicy(policy(userFile)).Load(filepath.Join(repo, "bz.star"))

		require.NoError(t, err)
	})

	t.Run("a bz.star in the home directory is fine", func(t *testing.T) {
		write(filepath.Join(home, "bz.star"), body)
		userFile := filepath.Join(home, ".config", "bz", "config.toml")

		_, err := NewLoader().WithEnvPolicy(policy(userFile)).Load(filepath.Join(home, "bz.star"))

		require.NoError(t, err)
	})
}
