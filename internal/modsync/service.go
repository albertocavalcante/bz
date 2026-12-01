package modsync

import (
	"context"
	"fmt"
	"strings"

	"github.com/albertocavalcante/bz/internal/config"
)

// Service orchestrates module syncing from source to destination.
type Service struct {
	cfg *config.Config
}

// NewService creates a new sync service.
func NewService(cfg *config.Config) *Service {
	return &Service{cfg: cfg}
}

// Options for running a sync workflow.
type Options struct {
	DryRun  bool     // Don't actually write, just log what would happen
	Verbose bool     // Print detailed progress
	Modules []string // Override workflow modules (if set, only sync these)
}

// Result contains the sync results.
type Result struct {
	ModulesProcessed int
	ModulesSkipped   int // Already existed
	ModulesWritten   int // Versions actually written or repaired
	VersionsPlanned  int // Versions identified for writing or repair in a dry run
	// Errors holds *Failure values, except for a canceled context.
	Errors []error
}

// Failure is one failed item of a sync run: a module version, a module, or
// the final publish step. Its text is "<Subject>: <Err>".
type Failure struct {
	Subject string // for example "rules_go@0.50.1", "module rules_go" or "finalize"
	Err     error
}

func (f *Failure) Error() string { return f.Subject + ": " + f.Err.Error() }

func (f *Failure) Unwrap() error { return f.Err }

// recordVersion records an inspected version or a completed change.
func (r *Result) recordVersion(changed, dryRun bool) {
	if !changed {
		r.ModulesSkipped++
	} else if dryRun {
		r.VersionsPlanned++
	} else {
		r.ModulesWritten++
	}
}

// Run executes a named workflow.
func (s *Service) Run(ctx context.Context, workflowName string, opts Options) (*Result, error) {
	// Find the workflow by name
	var workflow *config.Workflow
	for _, w := range s.cfg.Workflows {
		if w.Name == workflowName {
			workflow = w
			break
		}
	}

	if workflow == nil {
		return nil, fmt.Errorf("workflow %q not found (available: %s)", workflowName, strings.Join(s.ListWorkflows(), ", "))
	}

	if workflow.Versions.Type == "since" {
		return nil, errSinceUnsupported(workflow.Name)
	}
	if err := checkRangeBounds(workflow); err != nil {
		return nil, err
	}

	// Create and run the runner
	r, err := newRunner(ctx, workflow, opts)
	if err != nil {
		return nil, fmt.Errorf("initializing runner: %w", err)
	}
	defer r.close()

	return r.run(ctx), nil
}

// ListWorkflows returns the names of all defined workflows.
func (s *Service) ListWorkflows() []string {
	names := make([]string, len(s.cfg.Workflows))
	for i, w := range s.cfg.Workflows {
		names[i] = w.Name
	}
	return names
}

// GetWorkflow returns a workflow by name.
func (s *Service) GetWorkflow(name string) *config.Workflow {
	for _, w := range s.cfg.Workflows {
		if w.Name == name {
			return w
		}
	}
	return nil
}
