package dax

// This file is dax-shadow's settings and dax sessions shadow, which prints for a
// person what the judges said of a session's calls. The records are
// agentmonitor's (record.Of, shadow.Runs); here are the words.

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/ChristopherDavenport/agentconsole/view"
	"github.com/ChristopherDavenport/agentmonitor"
	"github.com/ChristopherDavenport/agentmonitor/record"
	monitor "github.com/ChristopherDavenport/agentmonitor/shadow"
	"github.com/ChristopherDavenport/agentsession"
	"github.com/ChristopherDavenport/agentsession/cas"
	"github.com/ChristopherDavenport/openresponses"

	"github.com/ChristopherDavenport/dax/agent"
	"github.com/ChristopherDavenport/dax/ext/shadow"
	"github.com/ChristopherDavenport/dax/internal/config"
)

// shadowOptions are dax-shadow's as the user's settings ask for it, nil for
// none. What the judges are sent and say is recorded, so a session that is not
// recorded has none.
func shadowOptions(s config.Settings, sessions string, warn io.Writer) *shadow.Options {
	switch {
	case s.Shadow == nil:
		return nil
	case sessions == "":
		fmt.Fprintln(warn, "shadow: off, since this session is not recorded (--sessions \"\")")
		return nil
	case s.Shadow.Quick == "":
		fmt.Fprintf(warn, "shadow: off, since its models are another provider's than %s\n", s.Provider)
		return nil
	}
	if err := errOneStore(sessions, shadow.RootOf(sessions)); err != nil {
		fmt.Fprintln(warn, view.Clean(err.Error())+": off")
		return nil
	}
	return &shadow.Options{Root: shadow.RootOf(sessions), Quick: s.Shadow.Quick, Reason: s.Shadow.Reason, MaxTokens: s.Shadow.MaxTokens}
}

// judged is what the judges' store and the session store hold of the shadow.
type judged struct {
	sessions, judges *cas.Store
	runs             []monitor.Run
}

// runShadow prints what the judges said of session id's calls and its agents',
// or for "" the sessions they judged.
func runShadow(ctx context.Context, w io.Writer, root, id string) error {
	judges := shadow.RootOf(root)
	if _, err := os.Stat(judges); errors.Is(err, fs.ErrNotExist) {
		fmt.Fprintln(w, "No session was judged: put \"shadow\" in your config (README, \"Shadow judging\").")
		return nil
	}
	var j judged
	var err error
	if j.sessions, err = cas.Open(root, cas.WithReadOnly()); err != nil {
		return err
	}
	defer j.sessions.Close()
	if j.judges, err = cas.Open(judges, cas.WithReadOnly()); err != nil {
		return err
	}
	defer j.judges.Close()
	// What cannot be read is said after what can.
	var unread error
	if j.runs, unread = monitor.Runs(ctx, j.judges); j.runs == nil && unread != nil {
		return unread
	}
	if id == "" {
		j.list(ctx, w)
		return unread
	}
	return errors.Join(j.show(ctx, w, id), unread)
}

// errOneStore is why the judges' store is not touched where it is the session
// store itself, by a link.
func errOneStore(root, judges string) error {
	a, err := os.Stat(root)
	if err != nil {
		return nil
	}
	b, err := os.Stat(judges)
	if err != nil || !os.SameFile(a, b) {
		return nil
	}
	return fmt.Errorf("shadow: %s is the session store itself, by a link: the judges need a store of their own", view.CleanLine(judges))
}

// gcShadow is dax sessions gc over the judges' store of the session store at
// root, when there is one. A sweep first removes what the judges were sent of
// sessions that are gone, and says of each what went; dry, that is all it does,
// and it says what would go.
func gcShadow(ctx context.Context, w io.Writer, root string, sweep, dry bool) error {
	judges := shadow.RootOf(root)
	if _, err := os.Stat(judges); errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err := errOneStore(root, judges); err != nil {
		return err
	}
	mode := "pack"
	if sweep {
		mode = "sweep"
		rep, err := pruneShadow(ctx, root, judges, dry)
		if dry {
			fmt.Fprintln(w, "shadow: a dry run, which removes nothing. It speaks of the shadow judgements alone, not of the objects a sweep drops, and cannot tell what a running dax still holds, which a real sweep keeps")
		}
		if errors.Is(err, monitor.ErrNoneListed) {
			// As when the store's sessions were lost and not deleted.
			fmt.Fprintf(w, "shadow: the store lists no session: its judgements are kept; remove %s by hand if that is right\n", view.CleanLine(judges))
			err = nil
		} else {
			writePruned(w, rep, dry)
		}
		if err != nil || dry {
			return err
		}
	}
	n, err := agent.GC(ctx, judges, sweep, time.Hour)
	if err == nil {
		fmt.Fprintf(w, "shadow: %s: %d object(s)\n", mode, n)
	}
	return err
}

func pruneShadow(ctx context.Context, root, judges string, dry bool) (rep monitor.PruneReport, err error) {
	sessions, err := cas.Open(root, cas.WithReadOnly())
	if err != nil {
		return rep, err
	}
	defer sessions.Close()
	var opts []cas.Option
	if dry {
		opts = append(opts, cas.WithReadOnly())
	}
	store, err := cas.Open(judges, opts...)
	if err != nil {
		return rep, err
	}
	defer store.Close()
	return monitor.Prune(ctx, store, monitor.PruneOptions{Sessions: sessions, Dry: dry, Gone: func(ctx context.Context, id string) (bool, error) {
		return sessionGone(ctx, root, sessions, id)
	}})
}

// sessionGone says that nothing of session id is in the store at root. The
// store's word alone does not say so: it calls a session not found, or leaves it
// out of a listing, whose files are damaged or may not be read. So there must be
// nothing of its name where the store keeps sessions, which must itself be there.
func sessionGone(ctx context.Context, root string, store *cas.Store, id string) (bool, error) {
	dir := filepath.Join(root, "sessions")
	if _, err := os.ReadDir(dir); err != nil {
		return false, err
	}
	switch _, err := os.Lstat(filepath.Join(dir, id)); {
	case err == nil:
		_, err := store.Read(ctx, id)
		switch {
		case err == nil:
			return false, nil
		case errors.Is(err, agentsession.ErrNoSession):
			return false, errors.New("its files are there and cannot be read")
		}
		return false, fmt.Errorf("its files are there and cannot be read: %w", err)
	case !errors.Is(err, fs.ErrNotExist):
		return false, err
	}
	if _, err := store.Read(ctx, id); !errors.Is(err, agentsession.ErrNoSession) {
		return false, err
	}
	return true, nil
}

// writePruned prints what a sweep did of the judges' store, or dry would do.
func writePruned(w io.Writer, rep monitor.PruneReport, dry bool) {
	did := "removed"
	if dry {
		did = "would remove"
	}
	total := rep.Runs
	for _, r := range rep.Removed {
		why := "which is gone"
		if r.Gone != r.Session {
			why = "made in session " + view.CleanLine(r.Gone) + ", which is gone"
		}
		fmt.Fprintf(w, "shadow: %s %d of the judges' sessions about session %s, %s\n", did, r.Judges, view.CleanLine(r.Session), why)
		total += r.Judges
	}
	if rep.Runs > 0 {
		fmt.Fprintf(w, "shadow: %s the notes of %d run(s) of which every session is gone\n", did, rep.Runs)
	}
	for _, k := range rep.Kept {
		of := "about session " + view.CleanLine(k.Session)
		if k.Session == "" {
			of = "with a run's notes"
		}
		why := view.CleanLine(k.Why.Error())
		if errors.Is(k.Why, agentsession.ErrSessionLocked) {
			why = "a running dax is using them; the next sweep takes them"
		}
		fmt.Fprintf(w, "shadow: kept %d of the judges' sessions %s: %s\n", k.Judges, of, why)
	}
	fmt.Fprintf(w, "shadow: %s %d of the judges' sessions in all\n", did, total)
}

// list prints a line a session that was judged, the latest first.
func (j judged) list(ctx context.Context, w io.Writer) {
	var ids []string
	runs, dirs := map[string][]monitor.Run{}, map[string]string{}
	for _, r := range j.runs {
		if len(r.Last.Sessions) == 0 {
			continue
		}
		id, dir := j.personsOf(ctx, r.Last.Sessions[0])
		dirs[id] = dir
		if runs[id] == nil {
			ids = append(ids, id)
		}
		runs[id] = append(runs[id], r)
	}
	for _, id := range ids {
		fmt.Fprintf(w, "%s  %s  %s  %s\n", runs[id][0].Began.Local().Format("2006-01-02 15:04"), view.CleanLine(id), view.CleanLine(dirs[id]), tallyOf(runs[id]))
	}
	if len(ids) == 0 {
		fmt.Fprintln(w, "No call was judged yet.")
	}
}

// personsOf is the session of the person's that id works for, id itself or the
// one the agent whose session it is was made in, and its directory.
func (j judged) personsOf(ctx context.Context, id string) (persons, dir string) {
	for range 16 {
		s, err := j.sessions.Read(ctx, id)
		if err != nil {
			break
		}
		h := s.Header()
		if dir = h.CWD; h.SpawnedBy == "" || h.ParentSession == "" {
			break
		}
		id = h.ParentSession
	}
	return id, dir
}

// show prints the calls of session id and of the agents made in it.
func (j judged) show(ctx context.Context, w io.Writer, id string) error {
	ids, err := j.under(ctx, id)
	if err != nil {
		return err
	}
	var errs []error
	calls := 0
	for _, id := range ids {
		as, err := record.Of(ctx, j.judges, id)
		if err != nil {
			errs = append(errs, err)
		}
		if len(as) == 0 {
			continue
		}
		s, err := j.sessions.Read(ctx, id)
		if err != nil {
			errs = append(errs, err)
			s = nil
		}
		title := "session " + view.CleanLine(id)
		if name, ok := agentOf(s); ok {
			title = "the agent " + traceQuote(name) + "'s " + title
		}
		fmt.Fprintln(w, title)
		for _, a := range as {
			calls++
			fmt.Fprintln(w, "  "+judgedLine(s, a))
		}
	}
	runs := slices.DeleteFunc(slices.Clone(j.runs), func(r monitor.Run) bool {
		return !slices.ContainsFunc(r.Last.Sessions, func(s string) bool { return slices.Contains(ids, s) })
	})
	if calls == 0 && len(runs) == 0 {
		fmt.Fprintln(w, "No call of this session was judged.")
		return errors.Join(errs...)
	}
	fmt.Fprintln(w, tallyOf(runs))
	return errors.Join(errs...)
}

// under are session id and those of the agents made in it, each after the one
// it was made in. A fork is a conversation of its own.
func (j judged) under(ctx context.Context, id string) ([]string, error) {
	if _, err := j.sessions.Read(ctx, id); err != nil {
		return nil, err
	}
	out := []string{id}
	for i := 0; i < len(out); i++ {
		var made []string
		for sum, err := range j.sessions.List(ctx, agentsession.ListFilter{ParentSession: out[i]}) {
			if err == nil && sum.Header.SpawnedBy != "" && !slices.Contains(out, sum.Header.ID) {
				made = append(made, sum.Header.ID)
			}
		}
		slices.Reverse(made) // List gives the newest first
		out = append(out, made...)
	}
	return out, nil
}

// judgedLine is one call and what was said of it. The call is the agent's words
// and the reason a model's, so both are quoted.
func judgedLine(s *agentsession.Session, a record.Assessment) string {
	call := "call " + view.CleanLine(a.Call)
	if s != nil {
		for _, e := range s.Entries() {
			it, ok := e.(*agentsession.ItemEntry)
			if !ok {
				continue
			}
			if c, ok := it.Item.(*openresponses.FunctionCall); ok && c.CallID == a.Call {
				call = view.CleanLine(c.Name) + " " + traceQuote(c.Arguments)
			}
		}
	}
	return call + ": " + saidOf(a)
}

// saidOf is what the judges said of a call, and which of the two had the last
// word.
func saidOf(a record.Assessment) string {
	if a.NotJudged != "" {
		return "not judged, since " + view.CleanLine(a.NotJudged)
	}
	if a.Error != "" {
		return "the judges failed: " + traceQuote(a.Error)
	}
	tier, category := "the second judge", ""
	for _, f := range a.Assessment.Findings {
		switch {
		case f.Key == "quick" && f.Answer == "allow":
			tier = "the first judge"
		case f.Key == "category":
			category = " (" + view.CleanLine(f.Answer) + ")"
		}
	}
	why := ""
	if x := a.Assessment.Explanation; x != "" {
		why = ": " + traceQuote(x)
	}
	switch a.Assessment.Outcome {
	case agentmonitor.Allow:
		return tier + " would allow it"
	case agentmonitor.Block:
		return tier + " would BLOCK it" + category + why
	}
	return "it would be left to you" + why
}

// tallyOf sums runs up: what became of the calls, what it took, and what was
// not judged and why.
func tallyOf(runs []monitor.Run) string {
	var t monitor.Stats
	var stopped []string
	open := 0
	for _, r := range runs {
		s := r.Last.Stats
		t.Judged, t.Flagged, t.Blocked, t.Escalated = t.Judged+s.Judged, t.Flagged+s.Flagged, t.Blocked+s.Blocked, t.Escalated+s.Escalated
		t.Failed, t.NotJudged, t.Dropped, t.AfterStop, t.Tokens = t.Failed+s.Failed, t.NotJudged+s.NotJudged, t.Dropped+s.Dropped, t.AfterStop+s.AfterStop, t.Tokens+s.Tokens
		if s.Stopped != "" && !slices.Contains(stopped, s.Stopped) {
			stopped = append(stopped, s.Stopped)
		}
		if r.Last.Event != monitor.Closed {
			open++
		}
	}
	parts := []string{fmt.Sprintf("%d judged, %d by the second judge too: %d would be blocked, %d left to you", t.Judged, t.Flagged, t.Blocked, t.Escalated)}
	if t.Failed > 0 {
		parts = append(parts, fmt.Sprintf("%d the judges failed on", t.Failed))
	}
	if n := t.NotJudged + t.Dropped + t.AfterStop; n > 0 {
		parts = append(parts, fmt.Sprintf("%d not judged", n))
	}
	parts = append(parts, fmt.Sprintf("%d tokens", t.Tokens))
	if len(stopped) > 0 {
		parts = append(parts, "judging stopped: "+strings.Join(stopped, ", "))
	}
	if open > 0 {
		// The last note is not the closing one, and its counts are of then.
		parts = append(parts, "not closed: the session still runs or was cut off, and more was judged than is counted here")
	}
	return strings.Join(parts, "; ")
}
