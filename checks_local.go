package dax

// Checks in a local session (--checks, the config's checks_file): the user's own
// file of checks, run in place on this machine through workspace-mcp's check
// package (ext/boxcheck). Where the tools run elsewhere the checks are the other
// side's: a box's are the box host config's, and an executor's or an ssh remote's
// are served there (`workspace-mcp serve --checks FILE`).

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/ChristopherDavenport/agentconsole/view"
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
	// Claim says dax-check is among the extensions: the checks are run here, a
	// box's or the other side's.
	Claim bool
	// Offered says the set is known to be offered here (a box that has or derives
	// checks, or checks run here), where an executor's may be absent.
	Offered bool
	// Note is a line to say at the start, "" for none.
	Note string
}

// checksFor says how settings have checks, for the session started in dir:
// the checks file, when the tools run on this machine; the box host config's
// checks (boxChecks of them) in a box; and the other side's over an executor or
// ssh. A checks file that does not apply says so in a line.
func checksFor(settings config.Settings, dir string, boxChecks int) (checkMode, error) {
	var m checkMode
	file := settings.ChecksFile
	switch {
	case settings.Box != nil:
		m.Claim = boxChecks > 0
		m.Offered = m.Claim
		if file != "" {
			m.Note = "checks: in a box the box host config's checks apply (its checks, profile or host); your checks_file (or --checks) does not"
		}
	case len(settings.Executor) > 0 || settings.ExecutorURL != "" || (settings.Workspace != nil && settings.Workspace.SSH != nil):
		// The file is this machine's, so it is not sent: the other side serves
		// its own (workspace-mcp serve --checks FILE), and dax claims them there.
		m.Claim = true
		if file != "" {
			m.Note = "checks: the tools run elsewhere, so your checks_file (or --checks) is not used: the checks there are that side's own (workspace-mcp serve --checks FILE on it)"
		}
		if settings.Workspace != nil && settings.Workspace.SSH != nil && len(settings.EcosystemChecks) > 0 {
			// workspace-mcp's SSHOptions has no way to pass --ecosystem-checks to the remote's serve.
			if m.Note != "" {
				m.Note += "\n"
			}
			m.Note += "checks: over ssh no checks are derived from the remote's project: the remote's serve takes --ecosystem-checks, which dax cannot pass it yet; start the checks there yourself (workspace-mcp serve --ecosystem-checks)"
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
		derived := deriveHere(dir, settings.EcosystemChecks)
		if l == nil && len(derived) > 0 {
			l = &boxcheck.Local{}
		}
		if l != nil {
			l.Derived = derived
			l.OnError = func(ref string, err error) {
				fmt.Fprintln(agent.Warnings(), view.Clean(fmt.Sprintf("check %s: %q", ref, err.Error())))
			}
			m.Local, m.Claim, m.Offered = l, true, true
		}
	}
	return m, nil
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

// deriveHere is the checks the project in dir has by its ecosystem, for the ecosystems
// enabled ("all" for every shipped one): found from the marker files by reading
// directory entries within the library's bounds, running nothing. A directory with no
// project, or one it cannot read, has none.
func deriveHere(dir string, enabled []string) []check.Derived {
	if len(enabled) == 0 || dir == "" {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	derived, _, err := check.DiscoverEcosystem(ctx, os.DirFS(dir), check.EcosystemOptions{Enabled: enabled})
	if err != nil {
		return nil
	}
	return derived
}
