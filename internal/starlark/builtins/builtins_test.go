package builtins

import (
	"errors"
	"os"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.starlark.net/starlark"

	bzstarlark "github.com/albertocavalcante/bz/internal/starlark"
)

func TestAll(t *testing.T) {
	t.Parallel()
	all := All()

	assert.Contains(t, all, "env")
	assert.Contains(t, all, "print")
	assert.Contains(t, all, "fail")
}

func TestEnv(t *testing.T) {
	// Set up test environment variables
	t.Setenv("BZ_TEST_VAR", "test_value")
	t.Setenv("BZ_TEST_EMPTY", "")

	tests := []struct {
		name     string
		code     string
		expected string
		wantErr  string
	}{
		{
			name:     "get existing var",
			code:     `env("BZ_TEST_VAR")`,
			expected: "test_value",
		},
		{
			name:     "get existing var with default",
			code:     `env("BZ_TEST_VAR", default="fallback")`,
			expected: "test_value",
		},
		{
			name:     "get missing var with default",
			code:     `env("BZ_NONEXISTENT", default="fallback")`,
			expected: "fallback",
		},
		{
			name:    "get missing var without default",
			code:    `env("BZ_NONEXISTENT")`,
			wantErr: "is not set",
		},
		{
			name:     "get empty var",
			code:     `env("BZ_TEST_EMPTY")`,
			expected: "",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			thread := &starlark.Thread{Name: "test"}

			SetEnvPolicy(thread, EnvPolicy{Allowed: []string{"BZ_TEST_VAR", "BZ_TEST_EMPTY", "BZ_NONEXISTENT"}})
			globals := starlark.StringDict{"env": Env}

			result, err := starlark.Eval(thread, "test.star", tt.code, globals)

			if tt.wantErr != "" {
				require.Error(t, err)
				assert.Contains(t, err.Error(), tt.wantErr)
				return
			}

			require.NoError(t, err)

			s, ok := starlark.AsString(result)
			require.True(t, ok, "expected string, got %T", result)
			assert.Equal(t, tt.expected, s)
		})
	}
}

func TestPrint(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name     string
		code     string
		expected string
	}{
		{
			name:     "simple string",
			code:     `print("hello")`,
			expected: "hello",
		},
		{
			name:     "multiple args",
			code:     `print("hello", "world")`,
			expected: "hello world",
		},
		{
			name:     "mixed types",
			code:     `print("count:", 42, "flag:", True)`,
			expected: "count: 42 flag: True",
		},
		{
			name:     "no args",
			code:     `print()`,
			expected: "",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			thread := &starlark.Thread{Name: "test"}

			var captured string
			thread.Print = func(_ *starlark.Thread, msg string) {
				captured = msg
			}

			globals := starlark.StringDict{"print": Print}

			_, err := starlark.Eval(thread, "test.star", tt.code, globals)
			require.NoError(t, err)
			assert.Equal(t, tt.expected, captured)
		})
	}
}

func TestPrint_DefaultsToStdout(t *testing.T) {
	oldStdout := os.Stdout
	r, w, err := os.Pipe()
	require.NoError(t, err)
	os.Stdout = w
	t.Cleanup(func() { os.Stdout = oldStdout })

	thread := &starlark.Thread{Name: "test"}
	_, err = starlark.Eval(thread, "test.star", `print("stdout test")`, starlark.StringDict{"print": Print})
	require.NoError(t, err)

	require.NoError(t, w.Close())
	os.Stdout = oldStdout
	buf := make([]byte, 1024)
	n, _ := r.Read(buf)
	assert.Equal(t, "stdout test\n", string(buf[:n]))
}

func TestFail(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name     string
		code     string
		expected string
	}{
		{
			name:     "simple message",
			code:     `fail("something went wrong")`,
			expected: "something went wrong",
		},
		{
			name:     "multiple args",
			code:     `fail("error:", "invalid", "config")`,
			expected: "error: invalid config",
		},
		{
			name:     "no args",
			code:     `fail()`,
			expected: "fail() called",
		},
		{
			name:     "mixed types",
			code:     `fail("count is", 42)`,
			expected: "count is 42",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			thread := &starlark.Thread{Name: "test"}
			globals := starlark.StringDict{"fail": Fail}

			_, err := starlark.Eval(thread, "test.star", tt.code, globals)

			require.Error(t, err)

			// Check that it's a FailError
			var failErr *FailError
			require.True(t, errors.As(err, &failErr), "expected FailError, got %T", err)
			assert.Equal(t, tt.expected, failErr.Message)
		})
	}
}

// --- Additional edge case tests ---

func TestEnv_MissingNameArg(t *testing.T) {
	t.Parallel()

	thread := &starlark.Thread{Name: "test"}
	globals := starlark.StringDict{"env": Env}

	_, err := starlark.Eval(thread, "test.star", `env()`, globals)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "name")
}

func TestEnv_WrongNameType(t *testing.T) {
	t.Parallel()

	thread := &starlark.Thread{Name: "test"}
	globals := starlark.StringDict{"env": Env}

	_, err := starlark.Eval(thread, "test.star", `env(42)`, globals)
	require.Error(t, err)
}

func TestEnv_NonStringDefault(t *testing.T) {
	// env() should accept non-string defaults because the default kwarg is
	// typed as starlark.Value
	t.Parallel()

	thread := &starlark.Thread{Name: "test"}
	SetEnvPolicy(thread, EnvPolicy{Allowed: []string{"BZ_VERY_UNLIKELY_SET_VAR_XYZ123"}})
	globals := starlark.StringDict{"env": Env}

	result, err := starlark.Eval(thread, "test.star", `env("BZ_VERY_UNLIKELY_SET_VAR_XYZ123", default=42)`, globals)
	require.NoError(t, err)
	i, ok := result.(starlark.Int)
	require.True(t, ok)
	v, _ := i.Int64()
	assert.Equal(t, int64(42), v)
}

func TestEnv_DeniedByDefault(t *testing.T) {
	t.Setenv("SECRET_TOKEN", "hunter2")
	thread := &starlark.Thread{Name: "test"}

	tests := []struct {
		name   string
		policy EnvPolicy
		code   string
		want   string
	}{
		{
			name:   "nothing listed",
			policy: EnvPolicy{ConfigFile: "/home/u/.config/bz/config.toml"},
			code:   `env("SECRET_TOKEN")`,
			want:   "test.star:1:4: env: reading \"SECRET_TOKEN\" is not allowed\n  help: a bz.star may only read variables listed in the user config; add env_allow = [\"SECRET_TOKEN\"] under [starlark] in /home/u/.config/bz/config.toml",
		},
		{
			name:   "another name listed",
			policy: EnvPolicy{Allowed: []string{"OTHER"}, ConfigFile: "/c.toml"},
			code:   `env("SECRET_TOKEN", default = "x")`,
			want:   "test.star:1:4: env: reading \"SECRET_TOKEN\" is not allowed\n  help: a bz.star may only read variables listed in the user config; add \"SECRET_TOKEN\" to the env_allow list under [starlark] in /c.toml",
		},
		{
			name:   "list already has entries",
			policy: EnvPolicy{Allowed: []string{"OTHER", "THIRD"}, ConfigFile: "/c.toml"},
			code:   `env("SECRET_TOKEN")`,
			want:   "test.star:1:4: env: reading \"SECRET_TOKEN\" is not allowed\n  help: a bz.star may only read variables listed in the user config; add \"SECRET_TOKEN\" to the env_allow list under [starlark] in /c.toml",
		},
		{
			name:   "no user config file",
			policy: EnvPolicy{},
			code:   `env("SECRET_TOKEN")`,
			want:   "test.star:1:4: env: reading \"SECRET_TOKEN\" is not allowed\n  help: a bz.star may only read variables listed in the user config; set HOME so bz can find ~/.config/bz/config.toml, then add env_allow = [\"SECRET_TOKEN\"] under [starlark]",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			SetEnvPolicy(thread, tt.policy)
			globals := starlark.StringDict{"env": Env}
			_, err := starlark.Eval(thread, "test.star", tt.code, globals)

			require.Error(t, err)
			assert.Equal(t, tt.want, bzstarlark.WrapError(err).Error())
			assert.NotContains(t, err.Error(), "hunter2")
		})
	}
}

func TestEnv_AllowedNameIsRead(t *testing.T) {
	t.Setenv("SECRET_TOKEN", "hunter2")
	thread := &starlark.Thread{Name: "test"}
	SetEnvPolicy(thread, EnvPolicy{Allowed: []string{"SECRET_TOKEN"}})
	globals := starlark.StringDict{"env": Env}

	result, err := starlark.Eval(thread, "test.star", `env("SECRET_TOKEN")`, globals)

	require.NoError(t, err)
	assert.Equal(t, `"hunter2"`, result.String())
}

func TestFail_WithKwargsError(t *testing.T) {
	t.Parallel()

	thread := &starlark.Thread{Name: "test"}
	globals := starlark.StringDict{"fail": Fail}

	_, err := starlark.Eval(thread, "test.star", `fail(msg="error")`, globals)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "unexpected keyword")
}

func TestFail_WithListArg(t *testing.T) {
	t.Parallel()

	thread := &starlark.Thread{Name: "test"}
	globals := starlark.StringDict{"fail": Fail}

	_, err := starlark.Eval(thread, "test.star", `fail("items:", [1, 2, 3])`, globals)
	require.Error(t, err)

	var failErr *FailError
	require.True(t, errors.As(err, &failErr))
	assert.Contains(t, failErr.Message, "items:")
	assert.Contains(t, failErr.Message, "[1, 2, 3]")
}

func TestFail_WithNone(t *testing.T) {
	t.Parallel()

	thread := &starlark.Thread{Name: "test"}
	globals := starlark.StringDict{"fail": Fail}

	_, err := starlark.Eval(thread, "test.star", `fail(None)`, globals)
	require.Error(t, err)

	var failErr *FailError
	require.True(t, errors.As(err, &failErr))
	assert.Equal(t, "None", failErr.Message)
}

func TestFailError_ErrorMethod(t *testing.T) {
	t.Parallel()

	e := &FailError{Message: "test failure"}
	assert.Equal(t, "test failure", e.Error())
}

func TestFailError_EmptyMessage(t *testing.T) {
	t.Parallel()

	e := &FailError{Message: ""}
	assert.Equal(t, "", e.Error())
}

func TestPrint_WithKwargs(t *testing.T) {
	t.Parallel()

	thread := &starlark.Thread{Name: "test"}

	var captured string
	thread.Print = func(_ *starlark.Thread, msg string) {
		captured = msg
	}

	globals := starlark.StringDict{"print": Print}

	_, err := starlark.Eval(thread, "test.star", `print("hello", name="world")`, globals)
	require.NoError(t, err)
	assert.Contains(t, captured, "hello")
	assert.Contains(t, captured, "name=world")
}

func TestPrint_WithList(t *testing.T) {
	t.Parallel()

	thread := &starlark.Thread{Name: "test"}

	var captured string
	thread.Print = func(_ *starlark.Thread, msg string) {
		captured = msg
	}

	globals := starlark.StringDict{"print": Print}

	_, err := starlark.Eval(thread, "test.star", `print([1, 2, 3])`, globals)
	require.NoError(t, err)
	assert.Equal(t, "[1, 2, 3]", captured)
}

func TestPrint_ReturnsNone(t *testing.T) {
	t.Parallel()

	thread := &starlark.Thread{Name: "test"}
	thread.Print = func(_ *starlark.Thread, _ string) {}

	globals := starlark.StringDict{"print": Print}

	result, err := starlark.Eval(thread, "test.star", `print("hello")`, globals)
	require.NoError(t, err)
	assert.Equal(t, starlark.None, result)
}

func TestAll_NoNilValues(t *testing.T) {
	t.Parallel()

	all := All()
	for name, val := range all {
		assert.NotNil(t, val, "builtin %q should not be nil", name)
	}
}

func TestFailError_ErrorEscapesControlCharacters(t *testing.T) {
	t.Parallel()
	err := &FailError{Message: "bad \x1b[31mred\nnext \u202e"}
	assert.Equal(t, "bad \\x1b[31mred\\x0anext \\u202e", err.Error())
}

func TestPrint_EscapesControlCharactersKeepingLayout(t *testing.T) {
	t.Parallel()
	var got string
	thread := &starlark.Thread{Name: "test"}
	thread.Print = func(_ *starlark.Thread, msg string) { got = msg }

	_, err := starlark.Eval(thread, "test.star", `print("a\x1b[2Jb\nc\td")`, starlark.StringDict{"print": Print})

	require.NoError(t, err)
	assert.Equal(t, "a\\x1b[2Jb\nc\td", got)
}

func TestEnv_NoPolicyOnTheThreadDeniesEverything(t *testing.T) {
	t.Setenv("SECRET_TOKEN", "hunter2")
	thread := &starlark.Thread{Name: "test"} // SetEnvPolicy never called

	_, err := starlark.Eval(thread, "test.star", `env("SECRET_TOKEN")`, starlark.StringDict{"env": Env})

	require.Error(t, err)
	assert.Equal(t, "test.star:1:4: env: reading \"SECRET_TOKEN\" is not allowed\n  help: a bz.star may only read variables listed in the user config; set HOME so bz can find ~/.config/bz/config.toml, then add env_allow = [\"SECRET_TOKEN\"] under [starlark]",
		bzstarlark.WrapError(err).Error())
}
