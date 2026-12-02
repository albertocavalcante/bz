package modules

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.starlark.net/starlark"

	bzstarlark "github.com/albertocavalcante/bz/internal/starlark"
	"github.com/albertocavalcante/bz/internal/starlark/builtins"
)

func newConfigInterpreter() *bzstarlark.Interpreter {
	opts := make([]bzstarlark.Option, 0, len(All()))
	for name, module := range All() {
		opts = append(opts, bzstarlark.WithModule(name, module))
	}
	interp := bzstarlark.New(opts...)
	SetWorkflowRegistry(interp.Thread())
	return interp
}

func writeConfig(t *testing.T, dir, name, src string) string {
	t.Helper()
	path := filepath.Join(dir, name)
	require.NoError(t, os.WriteFile(path, []byte(src), 0o600))
	return path
}

func TestRegistryFile_PathResolution(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	dir := t.TempDir()

	tests := []struct {
		name string
		path string
		want string
	}{
		{"relative to the config file", "./mirror", filepath.Join(dir, "mirror")},
		{"parent of the config file", "../mirror", filepath.Join(filepath.Dir(dir), "mirror")},
		{"tilde", "~/mirror", filepath.Join(home, "mirror")},
		{"absolute", "/var/mirror", "/var/mirror"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cfg := writeConfig(t, dir, "bz.star", "r = registry.file("+`"`+tt.path+`"`+")\n")
			globals, err := newConfigInterpreter().ExecFile(cfg)
			require.NoError(t, err)
			assert.Equal(t, tt.want, globals["r"].(*RegistryValue).URL)
		})
	}
}

func TestSyncWorkflow_DefinedInLoadedFile(t *testing.T) {
	dir := t.TempDir()
	main := writeConfig(t, dir, "bz.star", "load(\"./workflows.star\", \"unused\")\n")
	writeConfig(t, dir, "workflows.star", `
unused = 1
sync.workflow(
    name = "from-lib",
    origin = registry.http("https://bcr.bazel.build"),
    destination = registry.file("./out"),
    modules = ["rules_go"],
)
`)

	interp := newConfigInterpreter()
	_, err := interp.ExecFile(main)
	require.NoError(t, err)

	workflows := GetWorkflows(interp.Thread())
	require.Len(t, workflows, 1)
	assert.Equal(t, "from-lib", workflows[0].Name)
	assert.Equal(t, filepath.Join(dir, "out"), workflows[0].Destination.URL)
}

func TestSyncWorkflow_DuplicateName(t *testing.T) {
	dir := t.TempDir()
	cfg := writeConfig(t, dir, "bz.star", `bcr = registry.http("https://bcr.bazel.build")
out = registry.file("./out")
sync.workflow(name = "dev", origin = bcr, destination = out, modules = ["a"])
sync.workflow(name = "dev", origin = bcr, destination = out, modules = ["b"])
`)

	_, err := newConfigInterpreter().ExecFile(cfg)
	require.Error(t, err)
	assert.Equal(t,
		cfg+":4:14: sync.workflow: duplicate workflow name \"dev\" (first defined at "+cfg+":3:14)\n"+
			"  help: give each workflow a unique name",
		err.Error())
}

func TestRegistryFile_TildeWithoutHome(t *testing.T) {
	t.Setenv("HOME", "")
	t.Setenv("USERPROFILE", "")
	cfg := writeConfig(t, t.TempDir(), "bz.star", "r = registry.file(\"~/mirror\")\n")

	_, err := newConfigInterpreter().ExecFile(cfg)

	require.Error(t, err)
	assert.Equal(t, cfg+":1:18: registry.file: cannot expand ~ in \"~/mirror\": $HOME is not defined\n  help: set HOME or write an absolute path", err.Error())
}

// newTestThread returns a thread whose env policy allows the variable names
// the module tests use.
func newTestThread() *starlark.Thread {
	thread := &starlark.Thread{Name: "test"}
	builtins.SetEnvPolicy(thread, builtins.EnvPolicy{Allowed: []string{"MY_TOKEN", "REGISTRY_TOKEN", "TOKEN"}})
	return thread
}

func TestAuthBearerToken_EnvNameIsCheckedLikeEnv(t *testing.T) {
	cfg := writeConfig(t, t.TempDir(), "bz.star", "a = auth.bearer_token(env = \"BZ_REVIEW_SECRET\")\n")
	const help = "\n  help: a bz.star may only read variables listed in the user config; "

	interp := newConfigInterpreter()
	builtins.SetEnvPolicy(interp.Thread(), builtins.EnvPolicy{ConfigFile: "/c.toml"})
	_, err := interp.ExecFile(cfg)
	require.EqualError(t, err, cfg+":1:22: env: reading \"BZ_REVIEW_SECRET\" is not allowed"+help+"add env_allow = [\"BZ_REVIEW_SECRET\"] under [starlark] in /c.toml")

	interp = newConfigInterpreter()
	builtins.SetEnvPolicy(interp.Thread(), builtins.EnvPolicy{Allowed: []string{"OTHER"}, ConfigFile: "/c.toml"})
	_, err = interp.ExecFile(cfg)
	require.EqualError(t, err, cfg+":1:22: env: reading \"BZ_REVIEW_SECRET\" is not allowed"+help+"add \"BZ_REVIEW_SECRET\" to the env_allow list under [starlark] in /c.toml")

	interp = newConfigInterpreter()
	builtins.SetEnvPolicy(interp.Thread(), builtins.EnvPolicy{Allowed: []string{"BZ_REVIEW_SECRET"}})
	globals, err := interp.ExecFile(cfg)
	require.NoError(t, err)
	assert.Equal(t, "BZ_REVIEW_SECRET", globals["a"].(*AuthValue).EnvVar)
}

func TestAuthBearerToken_NoPolicyOnTheThreadDeniesEverything(t *testing.T) {
	thread := &starlark.Thread{Name: "test"} // SetEnvPolicy never called
	fn := AuthModule()["bearer_token"].(*starlark.Builtin)

	_, err := starlark.Call(thread, fn, nil, []starlark.Tuple{{starlark.String("env"), starlark.String("X")}})

	require.Error(t, err)
	assert.Contains(t, err.Error(), `env: reading "X" is not allowed`)
}
