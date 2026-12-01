package builtins

import (
	"fmt"
	"strings"

	"go.starlark.net/starlark"

	"github.com/albertocavalcante/bz/internal/display"
)

// Print is a Starlark builtin that outputs text.
// It writes through thread.Print when the thread sets one, else to stdout.
//
// Usage in Starlark:
//
//	print("Hello, world!")
//	print("Value:", x, "Count:", n)
var Print = starlark.NewBuiltin("print", printImpl)

func printImpl(thread *starlark.Thread, _ *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
	// Build the message from all arguments
	parts := make([]string, 0, len(args)+len(kwargs))
	for _, arg := range args {
		parts = append(parts, formatValue(arg))
	}

	// Append kwargs as key=value pairs
	for _, kv := range kwargs {
		key := string(kv[0].(starlark.String))
		parts = append(parts, fmt.Sprintf("%s=%s", key, formatValue(kv[1])))
	}

	// A bz.star runs on every config load, so what it prints is untrusted.
	msg := display.EscapeKeepLayout(strings.Join(parts, " "))

	if thread.Print != nil {
		thread.Print(thread, msg)
	} else {
		fmt.Println(msg)
	}

	return starlark.None, nil
}

// formatValue converts a Starlark value to a string for printing.
func formatValue(v starlark.Value) string {
	// For strings, return the raw value without quotes
	if s, ok := starlark.AsString(v); ok {
		return s
	}
	// For other types, use the String() representation
	return v.String()
}
