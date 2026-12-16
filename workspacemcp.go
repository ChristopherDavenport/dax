package dax

// This file is `dax workspace-mcp`, hidden: workspace-mcp's command
// (serve, box, box egress and box export-skill) run by this dax, serving
// dax's tool sets. A box's place runs it as its offering and its egress
// sidecar, so a box needs no program but this one.

import (
	"context"
	"fmt"
	"os"
	"os/signal"

	workspace "github.com/ChristopherDavenport/agentworkspace"
	"github.com/spf13/cobra"

	wscommand "github.com/ChristopherDavenport/workspace-mcp/command"
	"github.com/ChristopherDavenport/workspace-mcp/toolset"

	"github.com/ChristopherDavenport/dax/agent"
	"github.com/ChristopherDavenport/dax/internal/boxplace"
	"github.com/ChristopherDavenport/dax/tool"
)

// workspaceMCPWord is the word of dax's command line that reaches
// workspace-mcp's command, which a box runs this binary with
// (command.Options.Self).
const workspaceMCPWord = boxplace.Word

// commandExit is a failure the workspace-mcp command has already said on
// standard error: Main exits with its status and prints nothing more.
type commandExit struct{ status int }

func (e *commandExit) Error() string {
	return fmt.Sprintf("%s exited %d", workspaceMCPWord, e.status)
}

// newWorkspaceMCPCmd is dax workspace-mcp (runWorkspaceMCP). Its words and
// flags are not parsed here, so they are workspace-mcp's to define.
func newWorkspaceMCPCmd(p program) *cobra.Command {
	return &cobra.Command{
		Use:                workspaceMCPWord,
		Short:              "workspace-mcp's command, serving this program's tools",
		Hidden:             true,
		DisableFlagParsing: true,
		RunE: func(cmd *cobra.Command, args []string) error {
			return runWorkspaceMCP(cmd.Context(), args, p)
		},
	}
}

// runWorkspaceMCP runs workspace-mcp's command with args until it ends or
// a signal comes. As in runExecute, standard output carries what the
// command writes and nothing else: for as long as it runs, os.Stdout is
// standard error, so a stray print cannot corrupt the stream.
func runWorkspaceMCP(ctx context.Context, args []string, p program) error {
	ctx, stop := signal.NotifyContext(ctx, stopSignals...)
	defer stop()
	out := os.Stdout
	os.Stdout = os.Stderr
	defer func() { os.Stdout = out }()
	std := wscommand.Stdio{In: os.Stdin, Out: out, Err: os.Stderr}
	if status := wscommand.Main(ctx, args, std, p.workspaceMCPOptions()); status != 0 {
		return &commandExit{status: status}
	}
	return nil
}

// workspaceMCPOptions are what makes workspace-mcp's command this
// program's: its name and version, and the sets `dax execute` serves, each
// session's built at the read limit it asked for (agent.ServedSets).
func (p program) workspaceMCPOptions() wscommand.Options {
	return wscommand.Options{
		Name:    p.name + " " + workspaceMCPWord,
		Version: p.version,
		Self:    []string{workspaceMCPWord},
		Sets: func(_ workspace.Workspace, files *tool.Files) ([]toolset.Builder, error) {
			return agent.ServedSets(p.servedExtensions, files)
		},
	}
}
