package dax

// This file is `dax box`: status, ls and down over the places agentworkspace's
// place maker keeps on this machine. A --box session makes and ends its own
// place (place.go).

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/spf13/cobra"

	"github.com/ChristopherDavenport/agentconsole/view"
	workspace "github.com/ChristopherDavenport/agentworkspace"
	"github.com/ChristopherDavenport/agentworkspace/checkout"
	"github.com/ChristopherDavenport/agentworkspace/container"

	"github.com/ChristopherDavenport/dax/internal/boxplace"
)

// placeIDLabel is the docker label agentworkspace's checkout package puts on a
// place's containers, its value the place's ID. The package exports no name
// for it.
const placeIDLabel = "agentworkspace.checkout"

// placeMaker is what dax box asks of the place maker (workspace.Maker).
type placeMaker interface {
	Status(ctx context.Context, id string) (workspace.PlaceStatus, error)
	Discards(ctx context.Context, id string) (workspace.DiscardList, error)
	Return(ctx context.Context, id string) (workspace.Returned, error)
	Abandon(ctx context.Context, id string) (workspace.Returned, error)
}

// dockerPlaceMaker is the place maker over this machine's docker. What these
// commands ask of it needs none of what a box's profile gives a make.
func dockerPlaceMaker() (placeMaker, error) {
	m, err := checkout.NewDocker(checkout.DockerOptions{})
	if err != nil {
		return nil, fmt.Errorf("box: place maker: %w", err)
	}
	return m, nil
}

// boxDeps are what dax box acts through: the place maker and its state
// directory, and whether the person can be asked. Tests give fakes.
type boxDeps struct {
	maker    func() (placeMaker, error)
	stateDir func() string
	terminal func() bool
}

// defaultBoxDeps are the real ones.
func defaultBoxDeps() boxDeps {
	return boxDeps{
		maker:    dockerPlaceMaker,
		stateDir: boxplace.StateDir,
		terminal: func() bool { return isTerminal(os.Stdin) },
	}
}

// newBoxCmd is `dax box`: status, ls and down, for this machine's places; up,
// serve, pull and proxy, which are gone; and egress, which an older dax's
// place sidecar runs. What it prints goes to the command's output.
func newBoxCmd(p program, d boxDeps) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "box",
		Short: "the places --box runs the tools in: status, ls, down",
		Args:  cobra.NoArgs,
		RunE:  func(cmd *cobra.Command, _ []string) error { return cmd.Help() },
	}
	cmd.AddCommand(newBoxStatusCmd(d), newBoxLsCmd(d), newBoxDownCmd(d), newBoxEgressCmd())
	cmd.AddCommand(newBoxGoneCmds(p)...)
	return cmd
}

// newBoxGoneCmds are dax box up, and the box host's serve, pull and proxy,
// all gone: each stays, hidden, to say what to run instead.
func newBoxGoneCmds(p program) []*cobra.Command {
	var cmds []*cobra.Command
	for _, c := range []struct{ name, advice string }{
		{"up", "up is gone: run `%[1]s --box` in the project, which makes the box's place and ends it with the session (box.lifetime persistent keeps one across sessions)"},
		{"serve", "serve is gone with the box host: run `%[1]s --box` for a session's tools in a box; on another machine, log in and run it there, or use --workspace ssh://user@host/path, which runs the tools there without a box. Take a `%[1]s box serve` command out of executor.command and ~/.ssh/authorized_keys"},
		{"pull", "pull is gone with the box host: run `%[1]s --box` in the project; with box.mode clone, the default, the work comes back as branches when the place is returned"},
		{"proxy", "proxy is gone with the box host: it was the proxy of an older box's sidecar, and a `%[1]s --box` place starts its own. At the start of a box session %[1]s names an older box's containers and the command that removes them"},
	} {
		cmds = append(cmds, &cobra.Command{
			Use:    c.name,
			Short:  "gone: run with --box",
			Hidden: true,
			// Its old flags get the same answer as none.
			DisableFlagParsing: true,
			RunE: func(*cobra.Command, []string) error {
				return fmt.Errorf("%[1]s box "+c.advice, p.name)
			},
		})
	}
	return cmds
}

// cell is s, another program's or a box's word, as one cell of a table.
func cell(s string) string {
	return strings.NewReplacer("\n", " ", "\t", " ", "\r", " ").Replace(view.Clean(s))
}

// age is how long ago t was, in one unit; "?" for no time.
func age(t, now time.Time) string {
	d := now.Sub(t)
	switch {
	case t.IsZero():
		return "?"
	case d < time.Minute:
		return "0m"
	case d < time.Hour:
		return fmt.Sprintf("%dm", int(d/time.Minute))
	case d < 48*time.Hour:
		return fmt.Sprintf("%dh", int(d/time.Hour))
	}
	return fmt.Sprintf("%dd", int(d/(24*time.Hour)))
}

func writePlaces(w io.Writer, places []boxplace.PlaceRecord) error {
	tw := tabwriter.NewWriter(w, 0, 4, 2, ' ', 0)
	fmt.Fprintln(tw, "ID\tLOCATION\tMODE\tRUNTIME\tPERSISTENT\tHELD\tAGE\tSTATE")
	now := time.Now()
	yes := map[bool]string{true: "yes", false: "no"}
	for _, p := range places {
		fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s\n", p.ID, cell(p.Location), cell(string(p.Mode)), cell(string(p.Runtime)), yes[p.Persistent], yes[p.Held], age(p.Made, now), p.State)
	}
	return tw.Flush()
}

// What the help of status, ls and down says of looking at a place, and the
// last two of whose places they show: the maker's state directory is not
// dax's alone.
const (
	boxTakenHelp  = "A place is taken for a moment to look at it, so a session that starts on it\nthen is told it is busy."
	boxOthersHelp = "Every place in this state directory is shown, whichever program made it\n(workspace-mcp's box among them)."
)

// newBoxLsCmd is dax box ls: every place in the maker's state directory.
func newBoxLsCmd(d boxDeps) *cobra.Command {
	return &cobra.Command{
		Use:   "ls",
		Short: "every place on this machine",
		Long:  "List every place on this machine.\n\n" + boxTakenHelp + "\n\n" + boxOthersHelp,
		Args:  argsAtMost(0),
		RunE: func(cmd *cobra.Command, _ []string) error {
			places, err := boxplace.Places(d.stateDir())
			if err != nil {
				return err
			}
			if err := writePlaces(cmd.OutOrStdout(), places); err != nil {
				return err
			}
			for _, p := range places {
				if p.Err != "" {
					fmt.Fprintf(cmd.ErrOrStderr(), "%s: %s\n", p.ID, cell(p.Err))
				}
			}
			return nil
		},
	}
}

// placesHere are the places over the project of the current directory, and
// that directory.
func placesHere(stateDir string) (string, []boxplace.PlaceRecord, error) {
	wd, err := os.Getwd()
	if err != nil {
		return "", nil, err
	}
	_, project, err := projectPlace(wd)
	if err != nil {
		return "", nil, err
	}
	all, err := boxplace.Places(stateDir)
	if err != nil {
		return "", nil, err
	}
	return project, slices.DeleteFunc(all, func(p boxplace.PlaceRecord) bool { return p.Location != project }), nil
}

// newBoxStatusCmd is dax box status: the places of this directory, and what
// the maker reports of each one that no session holds.
func newBoxStatusCmd(d boxDeps) *cobra.Command {
	return &cobra.Command{
		Use:   "status",
		Short: "this directory's places, and the work in them",
		Long: "Show this directory's places, and the work in those no session holds.\n\n" + boxTakenHelp +
			"\nReading the work in a place can take up to a minute.",
		Args: argsAtMost(0),
		RunE: func(cmd *cobra.Command, _ []string) error {
			out := cmd.OutOrStdout()
			project, places, err := placesHere(d.stateDir())
			if err != nil {
				return err
			}
			fmt.Fprintf(out, "project  %s\n", cell(project))
			if len(places) == 0 {
				fmt.Fprintln(out, "no place: a --box session makes one")
				return nil
			}
			if err := writePlaces(out, places); err != nil {
				return err
			}
			var m placeMaker
			for _, p := range places {
				switch {
				case p.State != boxplace.PlaceMade:
					continue
				case p.Held:
					fmt.Fprintf(out, "%s: a running session holds it, so its repositories are not read\n", p.ID)
					continue
				}
				if m == nil {
					// The maker runs docker and git: none of the project's,
					// which a box may have written.
					wd, err := os.Getwd()
					if err != nil {
						return err
					}
					if err := leaveProjects(cmd.ErrOrStderr(), wd, wd); err != nil {
						return err
					}
					if m, err = d.maker(); err != nil {
						return err
					}
				}
				writePlaceWork(cmd.Context(), out, m, p.ID)
			}
			return nil
		},
	}
}

// writePlaceWork says what the place id's repositories hold and what a return
// would drop. What the maker cannot read is said, and not an error.
func writePlaceWork(ctx context.Context, w io.Writer, m placeMaker, id string) {
	st, err := m.Status(ctx, id)
	if err != nil {
		fmt.Fprintf(w, "%s: %s\n", id, view.Clean(err.Error()))
		return
	}
	for _, r := range st.Repos {
		head := r.Head
		if len(head) > 12 {
			head = head[:12]
		}
		branch := r.Branch
		if branch == "" {
			branch = "detached"
		}
		fmt.Fprintf(w, "%s: %s on %s at %s, %d changed, %d commits ahead\n", id, cell(r.Path), cell(branch), cell(head), r.Dirty, r.Ahead)
	}
	dl, err := m.Discards(ctx, id)
	switch {
	case err != nil:
		fmt.Fprintf(w, "%s: %s\n", id, view.Clean(err.Error()))
	case dl.Total > 0:
		fmt.Fprintf(w, "%s: a return drops %d files outside the repositories (%d bytes)\n", id, dl.Total, dl.Bytes)
	}
}

var boxDownRelations = relations{exclusive: []rule{{"return", "abandon", ""}}}

// newBoxDownCmd is dax box down: return or abandon the persistent place of
// this directory, or the place named.
func newBoxDownCmd(d boxDeps) *cobra.Command {
	var ret, abandon bool
	cmd := &cobra.Command{
		Use:   "down [ID]",
		Short: "return or abandon this directory's persistent place, or the place ID",
		Long: "Return or abandon this directory's persistent place, or the place ID.\n\n" + boxTakenHelp +
			"\n\n" + boxOthersHelp + "\nAn ID of any of them can be given.",
		Args:    argsAtMost(1),
		PreRunE: boxDownRelations.preRun,
		RunE: func(cmd *cobra.Command, args []string) error {
			p, err := downPlace(d.stateDir(), args)
			if err != nil {
				return err
			}
			if p.Held {
				return fmt.Errorf("box down: a running session holds place %s: use /return or /abandon there, or end that session first", p.ID)
			}
			// Nothing is known of such a place, its project and its mode
			// among them, so neither end is asked for, and the person is
			// told what to remove.
			if p.State == boxplace.PlaceUnreadable {
				return fmt.Errorf("box down: place %[1]s: its record cannot be read (%[2]s); nothing is removed. Work not yet returned may be in its directory, %[3]s. Remove that directory by hand, and its container if one is left: `docker ps -a --filter label=%[4]s=%[1]s`", p.ID, view.Clean(p.Err), view.Clean(filepath.Join(d.stateDir(), p.ID)), placeIDLabel)
			}
			// The maker runs docker and git: none of the place's project, or
			// of this directory's, which a box may have written.
			wd, err := os.Getwd()
			if err != nil {
				return err
			}
			if err := leaveProjects(cmd.ErrOrStderr(), wd, p.Location, wd); err != nil {
				return err
			}
			how := ""
			switch {
			case ret:
				how = "return"
			case abandon:
				how = "abandon"
			case d.terminal():
				fmt.Fprintf(cmd.OutOrStdout(), "place %s over %s (mode %s): return its work, or abandon it? [return/abandon] ", p.ID, cell(p.Location), cell(string(p.Mode)))
				line, err := bufio.NewReader(cmd.InOrStdin()).ReadString('\n')
				if err != nil && !errors.Is(err, io.EOF) {
					return err
				}
				how = strings.TrimSpace(line)
			}
			if how != "return" && how != "abandon" {
				return fmt.Errorf("box down: say which: --return lands place %s's work as branches, --abandon ends it without landing", p.ID)
			}
			m, err := d.maker()
			if err != nil {
				return err
			}
			ctx, cancel := context.WithTimeout(cmd.Context(), boxplace.ReturnTimeout)
			defer cancel()
			end, verb := m.Return, "returned"
			if how == "abandon" {
				end, verb = m.Abandon, "abandoned"
			}
			r, err := end(ctx, p.ID)
			if err != nil {
				fmt.Fprintln(cmd.OutOrStdout(), placeIndent(view.Clean(boxplace.Summary(r))))
				return fmt.Errorf("box down: place %s: %w", p.ID, errors.New(view.Clean(err.Error())))
			}
			fmt.Fprintf(cmd.OutOrStdout(), "place %s %s:\n%s\n", p.ID, verb, placeIndent(view.Clean(boxplace.Summary(r))))
			return nil
		},
	}
	defineFlags(cmd.Flags(), []flagDef{
		flagOf(&ret, "return", false, "carry the place's work back and end it"),
		flagOf(&abandon, "abandon", false, "end the place without landing its work"),
	})
	return cmd
}

// downPlace is the place dax box down ends: the one args names, or this
// directory's persistent place that has not ended. A place that is not
// persistent is the next session's sweep's.
func downPlace(stateDir string, args []string) (boxplace.PlaceRecord, error) {
	var none boxplace.PlaceRecord
	if len(args) == 1 {
		all, err := boxplace.Places(stateDir)
		if err != nil {
			return none, err
		}
		i := slices.IndexFunc(all, func(p boxplace.PlaceRecord) bool { return p.ID == args[0] })
		if i < 0 {
			return none, fmt.Errorf("box down: no place %q; see box ls", view.Clean(args[0]))
		}
		return all[i], nil
	}
	project, places, err := placesHere(stateDir)
	if err != nil {
		return none, err
	}
	places = slices.DeleteFunc(places, func(p boxplace.PlaceRecord) bool {
		return !p.Persistent || p.State == boxplace.PlaceEnded || p.State == boxplace.PlaceUnmade
	})
	switch len(places) {
	case 0:
		return none, fmt.Errorf("box down: no persistent place over %s; a session's place ends with it, or at the next session's sweep", cell(project))
	case 1:
		return places[0], nil
	}
	var ids []string
	for _, p := range places {
		ids = append(ids, p.ID)
	}
	return none, fmt.Errorf("box down: several persistent places over %s: name one of %s", cell(project), strings.Join(ids, ", "))
}

// newBoxEgressCmd is dax box egress, the hidden subcommand a place's
// sidecar ran before it was `dax workspace-mcp box egress`: the egress
// proxy agentworkspace's container package serves, with the arguments it
// reads (--listen, --rules, --check). It is kept for a persistent place
// made by an older dax, whose sidecar is run with these words. Its flags
// are not parsed here, so they are that package's to define.
func newBoxEgressCmd() *cobra.Command {
	return &cobra.Command{
		Use:                "egress",
		Short:              "the egress proxy a place's sidecar runs",
		Hidden:             true,
		DisableFlagParsing: true,
		RunE: func(cmd *cobra.Command, args []string) error {
			return container.ProxyMain(cmd.Context(), args, cmd.ErrOrStderr())
		},
	}
}
