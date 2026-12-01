package sbom

import "testing"

func TestInvalidGraph(t *testing.T) {
	dep := func(name, version string, deps ...string) Module {
		return Module{Name: name, Version: version, Registry: bcr, DirectDeps: deps}
	}
	tests := []struct {
		name    string
		graph   Graph
		wantErr string
	}{
		{
			name:  "uppercase dependency name",
			graph: Graph{Deps: []Module{dep("Rules_go", "1.0")}},
			wantErr: `dependency Rules_go@1.0: invalid module name "Rules_go": must start with a lowercase letter, ` +
				`end with a lowercase letter or digit, and contain only a-z, 0-9, '.', '-' and '_'`,
		},
		{
			name:    "unnamed dependency",
			graph:   Graph{Deps: []Module{dep("", "1.0")}},
			wantErr: `dependency @1.0: invalid module name "": must start with a lowercase letter, end with a lowercase letter or digit, and contain only a-z, 0-9, '.', '-' and '_'`,
		},
		{
			name:    "version with a slash",
			graph:   Graph{Deps: []Module{dep("rules_go", "1.0/../x")}},
			wantErr: `dependency rules_go@1.0/../x: invalid module version "1.0/../x": must match RELEASE[-PRERELEASE][+BUILD] using only A-Z, a-z, 0-9, '.', '-' and '+'`,
		},
		{
			name:    "invalid root name",
			graph:   Graph{Root: Module{Name: "My App"}},
			wantErr: `root module My App: invalid module name "My App": must start with a lowercase letter, end with a lowercase letter or digit, and contain only a-z, 0-9, '.', '-' and '_'`,
		},
		{
			name:    "duplicate dependency",
			graph:   Graph{Deps: []Module{dep("rules_go", "1.0"), dep("rules_go", "1.0")}},
			wantErr: "dependency rules_go@1.0 is listed twice",
		},
		{
			name:    "root edge to a missing module",
			graph:   Graph{Root: Module{Name: "app", DirectDeps: []string{"rules_go@1.0"}}},
			wantErr: "app depends on rules_go@1.0, which is not in the dependency list",
		},
		{
			name:    "transitive edge to a missing module",
			graph:   Graph{Deps: []Module{dep("rules_go", "1.0", "platforms@0.1")}, Transitive: true},
			wantErr: "rules_go depends on platforms@0.1, which is not in the dependency list",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			for format, build := range map[string]func(Graph) error{
				"spdx":      func(g Graph) error { _, err := SPDX(g, goldenMeta); return err },
				"cyclonedx": func(g Graph) error { _, err := CycloneDX(g, goldenMeta); return err },
			} {
				if err := build(tt.graph); err == nil || err.Error() != tt.wantErr {
					t.Errorf("%s: error = %v, want %q", format, err, tt.wantErr)
				}
			}
		})
	}
}

func TestDirectOnlyIgnoresDependencyEdges(t *testing.T) {
	g := Graph{Deps: []Module{{Name: "rules_go", Version: "1.0", Registry: bcr, DirectDeps: []string{"platforms@0.1"}}}}
	if _, err := SPDX(g, goldenMeta); err != nil {
		t.Errorf("SPDX: %v", err)
	}
	if _, err := CycloneDX(g, goldenMeta); err != nil {
		t.Errorf("CycloneDX: %v", err)
	}
}
