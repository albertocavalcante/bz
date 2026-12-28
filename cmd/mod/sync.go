package mod

import (
	"errors"
	"fmt"
	"io"
	"strings"

	"github.com/spf13/cobra"

	"github.com/albertocavalcante/bz/internal/cli"
	"github.com/albertocavalcante/bz/internal/cmdutil"
	"github.com/albertocavalcante/bz/internal/config"
	"github.com/albertocavalcante/bz/internal/display"
	"github.com/albertocavalcante/bz/internal/modsync"
)

var syncCmd = &cobra.Command{
	Use:   "sync <workflow>",
	Short: "Sync modules from source to destination registry",
	Long: `Sync modules from a source registry to a destination based on a workflow
defined in bz.star configuration.

Examples:
  # Run the "mirror-essential" workflow
  bz mod sync mirror-essential

  # Dry run to see what would be synced
  bz mod sync mirror-essential --dry-run

  # List available workflows (runs none)
  bz mod sync --list

  # Override modules to sync
  bz mod sync mirror-essential --modules rules_go,rules_python

  # Read the workflows from another file
  bz mod sync mirror-essential --file ci/bz.star
`,
	Args: cmdutil.AtMostOne("workflow"),
	RunE: runSync,
}

var (
	syncDryRun  bool
	syncVerbose bool
	syncList    bool
	syncModules []string
	syncFile    string
)

func configureSyncCmd() {
	syncCmd.Flags().BoolVarP(&syncDryRun, "dry-run", "n", false, "Show what would be synced without making changes")
	syncCmd.Flags().BoolVarP(&syncVerbose, "verbose", "v", false, "Print detailed progress")
	syncCmd.Flags().BoolVarP(&syncList, "list", "l", false, "List the workflows and run none; takes no workflow name, --dry-run or --modules")
	syncCmd.Flags().StringSliceVarP(&syncModules, "modules", "m", nil, "Override modules to sync (comma-separated)")
	syncCmd.Flags().StringVarP(&syncFile, "file", "f", "", "Starlark file that defines the workflows (default: ./bz.star, then ./.bz/config.star, then ~/.config/bz/config.star)")

	Cmd.AddCommand(syncCmd)
}

func runSync(cmd *cobra.Command, args []string) error {
	if syncList {
		if err := checkListAlone(cmd, args); err != nil {
			return err
		}
	} else if len(args) == 0 || args[0] == "" {
		return errWorkflowRequired
	}

	// Load config
	envPolicy, err := cli.StarlarkEnvPolicy()
	if err != nil {
		return err
	}
	loader := config.NewLoader().WithEnvPolicy(envPolicy)
	var cfg *config.Config

	if syncFile != "" {
		cfg, err = loader.Load(syncFile)
	} else {
		cfg, err = loader.LoadDefault()
	}

	if err != nil {
		return fmt.Errorf("loading config: %w", err)
	}

	// Create sync service
	svc := modsync.NewService(cfg)

	// If --list, print workflows and exit
	if syncList {
		workflows := svc.ListWorkflows()
		if len(workflows) == 0 {
			fmt.Fprintln(cmd.OutOrStdout(), "No workflows defined in configuration.")
			return nil
		}

		fmt.Fprintln(cmd.OutOrStdout(), "Available workflows:")
		for _, name := range workflows {
			w := svc.GetWorkflow(name)
			if w != nil && w.Description != "" {
				fmt.Fprintf(cmd.OutOrStdout(), "  %s - %s\n", display.Escape(name), display.Escape(w.Description))
			} else {
				fmt.Fprintf(cmd.OutOrStdout(), "  %s\n", display.Escape(name))
			}
		}
		return nil
	}

	workflowName := args[0]
	if workflow := svc.GetWorkflow(workflowName); workflow != nil &&
		(workflow.Origin.Type != "file" || workflow.Destination.Type != "file") {
		if err := cli.CheckOfflineAllowed("mod sync"); err != nil {
			return err
		}
	}

	// Build options
	opts := modsync.Options{
		DryRun:  syncDryRun,
		Verbose: syncVerbose,
		Modules: syncModules,
	}

	// Run the workflow
	result, err := svc.Run(cmdutil.CommandContext(cmd), workflowName, opts)
	if err != nil {
		return err
	}

	// Print results
	if syncVerbose || syncDryRun {
		fmt.Fprintln(cmd.OutOrStdout())
	}

	if syncDryRun {
		fmt.Fprintln(cmd.OutOrStdout(), "Dry run complete:")
	} else {
		fmt.Fprintln(cmd.OutOrStdout(), "Sync complete:")
	}
	fmt.Fprintf(cmd.OutOrStdout(), "  Modules processed: %d\n", result.ModulesProcessed)
	if syncDryRun {
		fmt.Fprintf(cmd.OutOrStdout(), "  Versions planned:  %d\n", result.VersionsPlanned)
		fmt.Fprintf(cmd.OutOrStdout(), "  Versions written:  %d\n", result.ModulesWritten)
		fmt.Fprintf(cmd.OutOrStdout(), "  Versions skipped:  %d\n", result.ModulesSkipped)
	} else {
		fmt.Fprintf(cmd.OutOrStdout(), "  Modules written:   %d\n", result.ModulesWritten)
		fmt.Fprintf(cmd.OutOrStdout(), "  Modules skipped:   %d\n", result.ModulesSkipped)
	}

	if len(result.Errors) > 0 {
		fmt.Fprintf(cmd.ErrOrStderr(), "  Failed:            %d\n", len(result.Errors))
		fmt.Fprintln(cmd.ErrOrStderr(), "Failures:")
		writeFailures(cmd.ErrOrStderr(), result.Errors)
		return cmdutil.AlreadyReported(fmt.Errorf("sync workflow %q: %d failure(s)", workflowName, len(result.Errors)))
	}

	return nil
}

// writeFailures lists each cause once. Failures with the same error share a
// line, and note and help lines shared by several causes follow them once,
// indented under the list, instead of repeating for every version. Subjects
// and causes can carry registry or server text, so every line is escaped.
func writeFailures(w io.Writer, errs []error) {
	type cause struct {
		subjects []string
		head     string
	}
	type group struct {
		tail   string
		causes []*cause
	}
	var groups []*group
	byTail := map[string]*group{}
	byText := map[string]*cause{}
	for _, err := range errs {
		subject, text := "", err.Error()
		if f, ok := errors.AsType[*modsync.Failure](err); ok {
			subject, text = f.Subject, f.Err.Error()
		}
		c := byText[text]
		if c == nil {
			head, tail, _ := strings.Cut(text, "\n")
			g := byTail[tail]
			if g == nil {
				g = &group{tail: tail}
				byTail[tail] = g
				groups = append(groups, g)
			}
			c = &cause{head: head}
			byText[text] = c
			g.causes = append(g.causes, c)
		}
		if subject != "" {
			c.subjects = append(c.subjects, display.Escape(subject))
		}
	}
	for _, g := range groups {
		for _, c := range g.causes {
			line := display.Escape(c.head)
			if len(c.subjects) > 0 {
				line = strings.Join(c.subjects, ", ") + ": " + line
			}
			fmt.Fprintf(w, "  - %s\n", line)
		}
		if g.tail != "" {
			for line := range strings.SplitSeq(g.tail, "\n") {
				fmt.Fprintf(w, "    %s\n", display.Escape(line))
			}
		}
	}
}

// checkListAlone rejects the inputs --list would silently ignore.
func checkListAlone(cmd *cobra.Command, args []string) error {
	if len(args) > 0 || cmd.Flags().Changed("dry-run") || cmd.Flags().Changed("modules") {
		return errListAlone
	}
	return nil
}

var (
	errWorkflowRequired = errors.New("workflow name is required\nhelp: bz mod sync <workflow>; bz mod sync --list shows the workflows")
	errListAlone        = errors.New("--list prints the workflows and runs none, so it takes no workflow name, --dry-run or --modules\nhelp: drop --list to run a workflow")
)
