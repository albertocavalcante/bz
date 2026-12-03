// Package releasegate holds the checks that gate a bz release: tag shape,
// archive checksums and the publish sequence.
package releasegate

import (
	"fmt"
	"regexp"
)

// Series is the version the release workflow currently accepts. Moving to the
// next version is a change to this constant and the workflow's tag trigger
// glob, which a test keeps in step.
const Series = "0.1.0"

var tagPattern = regexp.MustCompile(`^v` + regexp.QuoteMeta(Series) + `-rc\.[1-9][0-9]*$`)

// ValidateTag accepts only release candidate tags of Series, such as v0.1.0-rc.1.
func ValidateTag(tag string) error {
	if tagPattern.MatchString(tag) {
		return nil
	}
	return fmt.Errorf("expected a v%s release candidate tag such as v%s-rc.1, got %s", Series, Series, tag)
}
