package dax

// Checks in a local session (--checks, the config's checks_file): the user's own
// file of checks, run in place on this machine through workspace-mcp's check
// package (ext/boxcheck). Where the tools run elsewhere the checks are the other
// side's: a box's are the box host config's, and an executor's or an ssh remote's
// are served there (`workspace-mcp serve --checks FILE`; over ssh the session also asks the
// remote to derive the project's checks, agent.SSHOptions.EcosystemChecks).

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/ChristopherDavenport/agentconsole/view"
	"github.com/ChristopherDavenport/agentecosystem/project"
	workspace "github.com/ChristopherDavenport/agentworkspace"
	"github.com/ChristopherDavenport/agentworkspace/checkout"
	"github.com/ChristopherDavenport/workspace-mcp/check"

	"github.com/ChristopherDavenport/dax/agent"
	"github.com/ChristopherDavenport/dax/ext/boxcheck"
	"github.com/ChristopherDavenport/dax/internal/config"
)

// maxChecksFile bounds the file a session reads.
const maxChecksFile = 1 << 20

// checksFile is the file: the box host config's checks, kept runs and clip, which
// is also the file `workspace-mcp serve --checks` reads.
type checksFile struct {
	Checks         map[string]check.Check `json:"checks"`
	CheckKeptRuns  int                    `json:"check_kept_runs,omitempty"`
	CheckClipBytes int                    `json:"check_clip_bytes,omitempty"`
}

// checkMode is how a session has its checks.
type checkMode struct {
	// Local is the checks run in place here, nil with none.
	Local *boxcheck.Local
	// Note is a line to say at the start, "" for none.
	Note string
	// ProjectText is the text of the project's workspace.md files, which the place
	// statement shows (the config's project_file "on" in a local directory).
	ProjectText []workspace.ProjectText
	// PlaceNotes say which projects here get no check and why, in the place statement.
	PlaceNotes []workspace.Note
}

// checksFor says how settings have checks, for the session started in dir:
// the checks file, when the tools run on this machine; in a box, over an executor
// or ssh the other side's, whatever it serves (read when the session binds its tools). A checks file that does not apply says so in a line.
func checksFor(settings config.Settings, dir string) (checkMode, error) {
	var m checkMode
	file := settings.ChecksFile
	switch {
	case settings.Box != nil:
		if file != "" {
			m.Note = "checks: in a box the box host config's checks apply (its checks, profile or host); your checks_file (or --checks) does not"
		}
	case len(settings.Executor) > 0 || settings.ExecutorURL != "" || (settings.Workspace != nil && settings.Workspace.SSH != nil):
		// The file is this machine's, so it is not sent: the other side serves
		// its own (workspace-mcp serve --checks FILE), and dax claims them there.
		if file != "" {
			m.Note = "checks: the tools run elsewhere, so your checks_file (or --checks) is not used: the checks there are that side's own (workspace-mcp serve --checks FILE on it)"
		}
	case settings.Workspace != nil:
		if file != "" {
			m.Note = "checks: the tools act in a served workspace, which runs no checks of this machine's: your checks_file (or --checks) is not used"
		}
	default:
		// This machine's directory: the user's own file, and what its project's
		// ecosystem has, in place.
		var l *boxcheck.Local
		if file != "" {
			var err error
			if l, err = loadChecksFile(file, dir); err != nil {
				return m, err
			}
		}
		derived, skipped := deriveHere(dir, settings.FollowLinks, settings.EcosystemChecks)
		for _, n := range skipped {
			m.PlaceNotes = append(m.PlaceNotes, workspace.Note{Source: workspace.SourceMade, Text: n})
		}
		var projectChecks []project.Named
		if settings.ProjectFile && thisMachinesDirectory(settings) {
			var notes []string
			projectChecks, m.ProjectText, notes = projectHere(dir, settings.FollowLinks, derived, l)
			for _, n := range notes {
				fmt.Fprintln(agent.LabelledWarnings("dax"), view.Clean(n))
			}
		}
		if l == nil && (len(derived) > 0 || len(projectChecks) > 0) {
			l = &boxcheck.Local{}
		}
		if l != nil {
			l.Derived = derived
			l.Find = settings.EcosystemChecks
			l.Project = projectChecks
			l.OnError = func(ref string, err error) {
				fmt.Fprintln(agent.LabelledWarnings("dax"), view.Clean(fmt.Sprintf("check %s: %q", ref, err.Error())))
			}
			m.Local = l
		}
	}
	return m, nil
}

// thisMachinesDirectory says the session's tools act in this machine's own directory
// (the workspace is a workspace.Local): no box, no executor (command or URL) and no
// workspace of any other kind (ssh, a dialed URL, a hub). Project text and checks are read
// from disk here and run as the user, so they are offered nowhere else. It is the same test
// cli.go makes to build the Local workspace.
func thisMachinesDirectory(s config.Settings) bool {
	return s.Box == nil && len(s.Executor) == 0 && s.ExecutorURL == "" && s.Workspace == nil
}

// loadChecksFile reads the checks file path, which must lie outside project
// (links followed): a file the model's tools can write would let it write the
// plan. It is validated for running in place (check.ValidateInPlace).
func loadChecksFile(path, project string) (*boxcheck.Local, error) {
	abs, err := filepath.Abs(path)
	if err != nil {
		return nil, fmt.Errorf("checks file %s: %w", path, err)
	}
	in, err := liesWithin(abs, project)
	if err != nil {
		return nil, fmt.Errorf("checks file %s: %w", path, err)
	}
	if in {
		return nil, fmt.Errorf("checks file %s: it must be outside the project %s, where the model's tools could rewrite it", abs, project)
	}
	f, err := os.Open(abs)
	if err != nil {
		return nil, fmt.Errorf("checks file: %w", err)
	}
	defer f.Close()
	b, err := io.ReadAll(io.LimitReader(f, maxChecksFile+1))
	if err != nil || len(b) > maxChecksFile {
		return nil, fmt.Errorf("checks file %s: unreadable or over %d bytes", abs, maxChecksFile)
	}
	var cf checksFile
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&cf); err != nil {
		return nil, fmt.Errorf("checks file %s: %w", abs, err)
	}
	if err := dec.Decode(&struct{}{}); !errors.Is(err, io.EOF) {
		return nil, fmt.Errorf("checks file %s: data after the object", abs)
	}
	if len(cf.Checks) == 0 {
		return nil, fmt.Errorf("checks file %s: it names no check", abs)
	}
	if err := check.ValidateInPlace(cf.Checks); err != nil {
		return nil, fmt.Errorf("checks file %s: %w", abs, err)
	}
	if cf.CheckKeptRuns < 0 || cf.CheckKeptRuns > 64 || cf.CheckClipBytes < 0 || cf.CheckClipBytes > 64<<10 {
		return nil, fmt.Errorf("checks file %s: check_kept_runs is 0 to 64 and check_clip_bytes 0 to 65536", abs)
	}
	kept := cf.CheckKeptRuns
	if kept == 0 {
		kept = checkout.DefaultMaxKeptRuns
	}
	return &boxcheck.Local{Checks: cf.Checks, KeptRuns: kept, ClipBytes: cf.CheckClipBytes}, nil
}

// liesWithin says whether path is dir or lies under it, by name and with links
// followed, as far as each exists.
func liesWithin(path, dir string) (bool, error) {
	pa, err := filepath.Abs(path)
	if err != nil {
		return false, err
	}
	da, err := filepath.Abs(dir)
	if err != nil {
		return false, err
	}
	if lies(pa, da) {
		return true, nil
	}
	p, err := filepath.EvalSymlinks(pa)
	if err != nil {
		return false, err
	}
	d, err := filepath.EvalSymlinks(da)
	if err != nil {
		return false, err
	}
	return lies(p, d), nil
}

func lies(p, d string) bool {
	return p == d || strings.HasPrefix(p, strings.TrimSuffix(d, string(filepath.Separator))+string(filepath.Separator))
}

// filesHere is dir's files as the session's file tools see them, links into the
// directories of follow followed (follow_links); done closes them.
func filesHere(dir string, follow []string) (files fs.FS, done func(), err error) {
	l, err := workspace.NewLocal(dir, nil, followLinks(follow)...)
	if err != nil {
		return nil, nil, err
	}
	return l.FS(), func() { l.Close() }, nil
}

// deriveHere is the checks the project in dir has by its ecosystem, for the ecosystems
// enabled ("all" for every shipped one): found from the marker files by reading
// directory entries within the library's bounds, running nothing. A directory with no
// project, or one it cannot read, has none. A project behind a link into one of follow
// is found as one of dir's. The notes say which projects get no check
// and why, and that the search stopped short.
func deriveHere(dir string, follow, enabled []string) ([]check.Derived, []string) {
	if len(enabled) == 0 || dir == "" {
		return nil, nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	fsys, done, err := filesHere(dir, follow)
	if err != nil {
		return nil, nil
	}
	defer done()
	derived, rep, err := check.DiscoverEcosystem(ctx, fsys, check.EcosystemOptions{Enabled: enabled})
	if err != nil {
		return nil, nil
	}
	notes := check.SkippedNotes(rep)
	if rep.DirsCut || rep.EntriesCut || rep.ChecksCut {
		notes = append(notes, "ecosystem checks: the search for projects stopped short, so a project may be missing")
	}
	return derived, notes
}

// projectHere reads the workspace.md files of the directory dir (the user turned them on
// with project_file) as the in-place checks they declare, merged against the names the
// ecosystems ship (derived) and the user's own file's (configured, which may be nil), and
// their text for the place statement. A file the reader refuses contributes nothing and a
// note says so; nothing is run.
func projectHere(dir string, follow []string, derived []check.Derived, configured *boxcheck.Local) (checks []project.Named, texts []workspace.ProjectText, notes []string) {
	if dir == "" {
		return nil, nil, nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	fsys, done, err := filesHere(dir, follow)
	if err != nil {
		return nil, nil, nil
	}
	defer done()
	files, ns, _ := check.ReadProject(ctx, fsys)
	notes = append(notes, ns...)
	var dn, cn []string
	for _, d := range derived {
		dn = append(dn, d.Name)
	}
	if configured != nil {
		for n := range configured.Checks {
			cn = append(cn, n)
		}
	}
	merged, mnotes := project.Merge(files, dn, cn)
	for _, n := range mnotes {
		notes = append(notes, "workspace.md: "+strings.Join(strings.Fields(n), " "))
	}
	// The ask shows everything a grant covers and cuts nothing: a check whose whole text
	// is over the bound is not offered.
	for _, n := range merged {
		if _, ok := boxcheck.ProjectAsk(n); !ok {
			notes = append(notes, fmt.Sprintf("workspace.md: check %s is too long to show in full before it runs, so it is not offered here", view.Clean(n.Name)))
			continue
		}
		checks = append(checks, n)
	}
	texts, leftOut := check.ProjectTexts(files)
	if leftOut > 0 {
		notes = append(notes, fmt.Sprintf("workspace.md: the text of %d more files is left out of the place statement: read the files", leftOut))
	}
	return checks, texts, notes
}
