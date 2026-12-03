package releasegate

import (
	"os"
	"regexp"
	"testing"
)

func TestValidateTag(t *testing.T) {
	for _, tag := range []string{"v0.1.0-rc.1", "v0.1.0-rc.9", "v0.1.0-rc.10", "v0.1.0-rc.123"} {
		if err := ValidateTag(tag); err != nil {
			t.Errorf("ValidateTag(%q) = %v, want nil", tag, err)
		}
	}
	for _, tag := range []string{
		"", "v0.1.0", "v0.1.0-rc.0", "v0.1.0-rc.01", "v0.1.0-rc.", "v0.1.0-rc.1a",
		"v0.1.0-rc.1\n", "v0.1.1-rc.1", "v0x1.0-rc.1", "0.1.0-rc.1", "refs/tags/v0.1.0-rc.1", "v0.1.0-rc.-1",
	} {
		err := ValidateTag(tag)
		if err == nil {
			t.Errorf("ValidateTag(%q) = nil, want error", tag)
			continue
		}
		want := "expected a v0.1.0 release candidate tag such as v0.1.0-rc.1, got " + tag
		if err.Error() != want {
			t.Errorf("ValidateTag(%q) = %q, want %q", tag, err, want)
		}
	}
}

// The workflow trigger glob and build matrix cannot call this package, so a
// test keeps them in step with Series and Targets.
func TestWorkflowMatchesPackage(t *testing.T) {
	yml, err := os.ReadFile("../../.github/workflows/release.yml")
	if err != nil {
		t.Fatal(err)
	}
	glob := `- "v` + Series + `-rc.[1-9]*"`
	if !regexp.MustCompile(regexp.QuoteMeta(glob)).Match(yml) {
		t.Errorf("release.yml trigger does not contain %s", glob)
	}
	entries := regexp.MustCompile(`(?m)^\s+- os: \S+\n\s+goos: (\S+)\n\s+goarch: (\S+)\n\s+name: (\S+)`).FindAllStringSubmatch(string(yml), -1)
	if len(entries) != len(Targets) {
		t.Fatalf("release.yml matrix has %d entries, Targets has %d", len(entries), len(Targets))
	}
	for i, e := range entries {
		want := Targets[i]
		if got := (Target{Name: e[3], GOOS: e[1], GOARCH: e[2]}); got != want {
			t.Errorf("matrix entry %d = %+v, want %+v", i, got, want)
		}
	}
}
