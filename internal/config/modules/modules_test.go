package modules

import (
	"testing"
)

func TestAll_ReturnsExpectedModules(t *testing.T) {
	t.Parallel()

	modules := All()

	expectedKeys := []string{"registry", "auth", "sync"}
	for _, key := range expectedKeys {
		if _, ok := modules[key]; !ok {
			t.Errorf("All() missing expected module %q", key)
		}
	}

	if len(modules) != len(expectedKeys) {
		t.Errorf("All() returned %d modules, want %d", len(modules), len(expectedKeys))
	}
}

func TestAll_ModulesHaveEntries(t *testing.T) {
	t.Parallel()

	modules := All()

	for name, dict := range modules {
		if len(dict) == 0 {
			t.Errorf("module %q has no entries", name)
		}
	}
}
