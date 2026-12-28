package bzconfig

import (
	"errors"
	"fmt"
	"io/fs"
	"strconv"

	"github.com/albertocavalcante/bz/internal/display"
)

// DisplayPath renders a path for a message. A printable path is shown as
// is. Anything else (control characters such as newline or ESC,
// non-printable runes, invalid UTF-8) is shown Go-quoted (strconv.Quote),
// so an attacker-chosen name cannot inject terminal escape sequences or
// fake lines into bz's output.
func DisplayPath(p string) string {
	if display.Printable(p) {
		return p
	}
	return strconv.Quote(p)
}

// cleanErr re-renders a *fs.PathError, whose message embeds the raw path,
// with DisplayPath. The underlying error stays wrapped for errors.Is.
func cleanErr(err error) error {
	if pe, ok := errors.AsType[*fs.PathError](err); ok {
		return fmt.Errorf("%s %s: %w", pe.Op, DisplayPath(pe.Path), pe.Err)
	}
	return err
}
