package boxplace

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"time"
	"unicode"

	"github.com/ChristopherDavenport/agenttool"
	agentworkspace "github.com/ChristopherDavenport/agentworkspace"
	"github.com/ChristopherDavenport/workspace-mcp/box"
	"github.com/ChristopherDavenport/workspace-mcp/connect"
	"github.com/ChristopherDavenport/workspace-mcp/maker"
	"github.com/ChristopherDavenport/workspace-mcp/tools"
)

// ReturnTimeout bounds a session's return or abandon, which the harness calls
// with a context of its own (Lifecycle). It is the box server's own bound.
const ReturnTimeout = 10 * time.Minute

// The lifecycle tools' names, as the box server serves them.
const (
	toolMake    = "make"
	toolReturn  = "return"
	toolAbandon = "abandon"
	toolSweep   = "sweep"
	toolDerive  = "derive"
	toolReissue = "reissue"
	toolDrop    = "drop"
)

// Caller is what the box's tools are called through: a connected executor's
// Call (connect.Remote's), or any other that answers a call the same way.
type Caller interface {
	Call(ctx context.Context, c connect.Call) (agenttool.Result, error)
}

// Lifecycle is the harness's client of a box server's lifecycle tools: the
// sweep at a session's start, the make, and the return or abandon at its end.
// Each call runs inline, as the harness's own, so a call that answers a task is
// an error, as connect.Maker's is.
type Lifecycle struct{ c Caller }

// NewLifecycle is the lifecycle client that calls the box through c.
func NewLifecycle(c Caller) *Lifecycle { return &Lifecycle{c: c} }

// makeArgs are make's arguments: the mode and persistence the call chooses. The
// box refuses a mode or persistence its server does not allow.
type makeArgs struct {
	Mode       agentworkspace.MakeMode `json:"mode,omitempty"`
	Persistent bool                    `json:"persistent,omitempty"`
}

// Sweep finds the places left behind and settles them, and answers what was
// done with each. It runs before a make.
func (l *Lifecycle) Sweep(ctx context.Context) ([]agentworkspace.Swept, error) {
	var out []agentworkspace.Swept
	err := l.call(ctx, toolSweep, struct{}{}, &out, &out)
	return out, err
}

// Make makes the session's place in mode, persistent or not, when the box
// server allows them. found reports whether the box took the location's running
// persistent place rather than making one; a box that does not say reads as
// made. On an error, the place the make left behind, if any, comes back beside
// it.
func (l *Lifecycle) Make(ctx context.Context, mode agentworkspace.MakeMode, persistent bool) (agentworkspace.Made, bool, error) {
	var ans struct {
		Made  agentworkspace.Made `json:"made"`
		Found bool                `json:"found"`
	}
	var partial agentworkspace.Made
	if err := l.call(ctx, toolMake, makeArgs{Mode: mode, Persistent: persistent}, &ans, &partial); err != nil {
		return partial, false, err
	}
	return ans.Made, ans.Found, nil
}

// Return brings the session's place's work back to its location. The call is
// not cut by ctx's cancel: it ends when the box's maker does, or at
// ReturnTimeout. A partial result comes back beside an error.
func (l *Lifecycle) Return(ctx context.Context) (agentworkspace.Returned, error) {
	return l.end(ctx, toolReturn)
}

// Abandon ends the session's place and brings back what its return can, under
// the same bound as Return.
func (l *Lifecycle) Abandon(ctx context.Context) (agentworkspace.Returned, error) {
	return l.end(ctx, toolAbandon)
}

// end is Return or Abandon: the tool runs under ReturnTimeout, and ctx's cancel
// does not reach it.
func (l *Lifecycle) end(ctx context.Context, tool string) (agentworkspace.Returned, error) {
	return l.endWith(ctx, tool, false)
}

// ReturnDropping is Return with the derived places the place still holds
// dropped (drop_peers): what Return refuses to end while any is live.
func (l *Lifecycle) ReturnDropping(ctx context.Context) (agentworkspace.Returned, error) {
	return l.endWith(ctx, toolReturn, true)
}

// AbandonDropping is Abandon with the derived places the place still holds dropped.
func (l *Lifecycle) AbandonDropping(ctx context.Context) (agentworkspace.Returned, error) {
	return l.endWith(ctx, toolAbandon, true)
}

// PeersRefusal says whether err is a return's or abandon's refusal because the place
// still holds derived places, and gives the box's own list of what would be lost.
func PeersRefusal(err error) (list string, ok bool) {
	if err == nil {
		return "", false
	}
	text := err.Error()
	_, after, found := strings.Cut(text, "still holds derived places that would be lost: ")
	if !found {
		return "", false
	}
	list, _, _ = strings.Cut(after, ". Bring the held ones")
	return list, true
}

func (l *Lifecycle) endWith(ctx context.Context, tool string, dropPeers bool) (agentworkspace.Returned, error) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), ReturnTimeout)
	defer cancel()
	var out agentworkspace.Returned
	var raw json.RawMessage
	args := struct {
		DropPeers bool `json:"drop_peers,omitempty"`
	}{dropPeers}
	if err := l.call(ctx, tool, args, &raw, &out); err != nil {
		return out, err
	}
	if err := json.Unmarshal(raw, &out); err != nil {
		return out, fmt.Errorf("boxplace: %s answered what is not its result: %w", tool, err)
	}
	if tool == toolReturn {
		// The box's return says, for each configured check, whether the tree it
		// carried is the tree the check last ran on. Summary shows a return's
		// notes, so the words are not dropped.
		var ans struct {
			Checks []returnedCheck `json:"checks"`
		}
		if json.Unmarshal(raw, &ans) == nil {
			out.Notes = append(out.Notes, checkLines(ans.Checks)...)
		}
	}
	return out, nil
}

// call runs tool with args inline: ctx carries no task store, so the box runs
// the tool in the call. A task answer is an error. On success the answer's
// text is decoded into out. On an error, the partial result the failure record
// carries, if any, is decoded into partial, and the error stands with the
// tool's text.
func (l *Lifecycle) call(ctx context.Context, tool string, args, out, partial any) error {
	raw, err := json.Marshal(args)
	if err != nil {
		return err
	}
	ctx = agenttool.ContextWithTasks(ctx, nil)
	res, err := l.c.Call(ctx, connect.Call{Tool: tool, Call: agenttool.Call{Args: raw}})
	f, hasFailure := failureOf(res.Details)
	if err != nil {
		if hasFailure && len(f.Partial) > 0 {
			// A partial that does not decode leaves the value out; the error stands.
			_ = json.Unmarshal(f.Partial, partial)
		}
		if hasFailure && f.ModeUnsupported {
			return modeError{err}
		}
		return err
	}
	if res.Task != nil {
		return fmt.Errorf("boxplace: %s ran as a task, which the lifecycle client does not wait for", tool)
	}
	text := tools.Text(res)
	if err := json.Unmarshal([]byte(text), out); err != nil {
		return fmt.Errorf("boxplace: %s answered %q, which is not its result: %w", tool, text, err)
	}
	return nil
}

// failure is the record a box's error result carries, in maker's namespace: the
// partial result beside the error, and whether the error is
// workspace.ErrModeUnsupported.
type failure struct {
	ModeUnsupported bool            `json:"mode_unsupported,omitempty"`
	Partial         json.RawMessage `json:"partial,omitempty"`
}

// failureOf is the failure record in details, which is the record itself in
// process and the RemoteRecord an MCP client makes of it.
func failureOf(details any) (failure, bool) {
	rec, err := agenttool.RecordOf(details)
	if err != nil || rec == nil || rec.NS != maker.RecordNS {
		return failure{}, false
	}
	var f failure
	if err := json.Unmarshal(rec.Data, &f); err != nil {
		return failure{}, false
	}
	return f, true
}

// modeError is the error of a mode the maker does not support: its text is the
// tool's, and errors.Is matches workspace.ErrModeUnsupported as well.
type modeError struct{ err error }

func (e modeError) Error() string   { return e.err.Error() }
func (e modeError) Unwrap() []error { return []error{agentworkspace.ErrModeUnsupported, e.err} }

// returnedCheck is one check's part of the box's return result
// (workspace-mcp's box, the "checks" member): the check's last run and whether
// the tree the return carried is the tree that run was of.
type returnedCheck struct {
	Check     string `json:"check"`
	LastRun   int    `json:"last_run"`
	State     string `json:"state"`
	TreeIsRun string `json:"returned_tree_is_run"`
	Unnamed   []struct {
		Path string   `json:"path"`
		Refs []string `json:"refs"`
	} `json:"unnamed"`
	Note string `json:"unnamed_note"`
	// Manifests are the manifests (go.mod, go.sum) the last run found changed since the
	// start, and Reason says why a check is missing.
	Manifests []string `json:"manifests_changed"`
	Reason    string   `json:"reason"`
}

// checkLines are the lines a return says of its checks, one for each, and one
// for the heads it carried that no check covers. The words are the box's, made
// one short line each.
func checkLines(cs []returnedCheck) []string {
	var lines []string
	unnamed := map[string]bool{}
	for _, c := range cs {
		var line string
		switch c.State {
		case "missing":
			line = fmt.Sprintf("check %s: missing: it existed when the place was made, but its project marker is gone, so nothing checks that work", shortLine(c.Check))
		case "none":
			line = fmt.Sprintf("check %s: not run, so the returned work is not verified by it", shortLine(c.Check))
		default:
			line = fmt.Sprintf("check %s: %s (run %d)", shortLine(c.Check), shortLine(c.State), c.LastRun)
			switch c.TreeIsRun {
			case "true":
				line += " on the tree returned"
			case "false":
				line += ", but the tree returned is not the tree it ran on: the work changed after it"
			default:
				line += "; whether the tree returned is the tree it ran on is not known"
			}
		}
		if len(c.Manifests) > 0 {
			var names []string
			for _, m := range c.Manifests {
				names = append(names, shortLine(m))
			}
			line += "; " + strings.Join(names, ", ") + " changed since the session started, so a pass may rest on that"
		}
		lines = append(lines, line)
		if c.Note != "" {
			for _, u := range c.Unnamed {
				unnamed[shortLine(u.Path)] = true
			}
		}
	}
	if len(unnamed) > 0 {
		var paths []string
		for p := range unnamed {
			paths = append(paths, p)
		}
		slices.Sort(paths)
		lines = append(lines, "carried but not covered by any check: "+strings.Join(paths, ", "))
	}
	return lines
}

// shortLine is s with each control character made a space, cut to 120 bytes:
// it is the box's text, shown on a person's terminal.
func shortLine(s string) string {
	s = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return ' '
		}
		return r
	}, s)
	if len(s) > 120 {
		s = strings.ToValidUTF8(s[:120], "") + "..."
	}
	return s
}

// Derive derives a place for a peer from the session's place: the handle, which names
// it to the model. The harness made the token and sends only its verifier, so
// nothing the box answers can hold the token. The call is the harness's: its
// set (box.PeerPlaceSetID) is asked for by the connection that makes it.
func (l *Lifecycle) Derive(ctx context.Context, verifier string) (box.DeriveResult, error) {
	var out box.DeriveResult
	err := l.call(ctx, toolDerive, struct {
		Verifier string `json:"verifier"`
	}{verifier}, &out, nil)
	return out, err
}

// Reissue gives the derived place with the handle a new token, by its verifier: the
// old token opens nothing from then on. The box refuses while a session holds the
// place and once it is over, in fixed words.
func (l *Lifecycle) Reissue(ctx context.Context, handle, verifier string) (box.ReissueResult, error) {
	var out box.ReissueResult
	err := l.call(ctx, toolReissue, struct {
		Handle   string `json:"handle"`
		Verifier string `json:"verifier"`
	}{handle, verifier}, &out, nil)
	return out, err
}

// Derived lists the derived places the place holds, each with its state, as the
// derived tool tells them.
func (l *Lifecycle) Derived(ctx context.Context) ([]box.PeerView, error) {
	var out struct {
		Derived []box.PeerView `json:"derived"`
	}
	err := l.call(ctx, "derived", struct{}{}, &out, nil)
	return out.Derived, err
}

// Drop drops the derived place with the handle, whatever state it is in.
func (l *Lifecycle) Drop(ctx context.Context, handle string) error {
	var out json.RawMessage
	return l.call(ctx, toolDrop, struct {
		Handle string `json:"handle"`
	}{handle}, &out, nil)
}
