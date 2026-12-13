// Package boxfetch is dax-box, the extension of box_fetch: the packages a
// box with no network needs, fetched on the box host for the project in
// the box, after the person has been asked about the manifests' changes.
// The tool exists only in a process box made for this dax run (Env's
// BoxFetcher is nil otherwise). It is built only from what package
// extension offers any extension.
package boxfetch

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/ChristopherDavenport/agentkit"
	"github.com/ChristopherDavenport/agenttool"

	"github.com/ChristopherDavenport/dax/extension"
)

// Name is the extension's name, and so its rules' source:
// extension:dax-box.
const Name = "dax-box"

// Tool is the fetch's tool.
const Tool = "box_fetch"

// outputTail is the most of a download's output the result shows: the
// end of it, where the failure is.
const outputTail = 8 << 10

// maxClaims is how many prepared fetches the tool keeps for calls the
// policy has not yet run. Past it, the oldest is dropped on the box host.
const maxClaims = 16

// reuseWithin is how long a prepared fetch, or a prepare that failed, is
// taken again for a claim on the same arguments when the reading names no
// call (extension.DecidingCall). The session reads a call's claim more than
// once while it decides it (the hook whose Rewrite runs, and the policy
// whose question shows the Text), and each reading must name the same
// prepared fetch or the same failure, or the person would be asked about
// one snapshot and another would run. The session marks each reading with
// the call it decides, and a marked reading takes the claim made for that
// call however long ago, so a slow hook between readings changes nothing;
// the window is only for a reading the session did not mark. A later call
// is another call, so a call after a denial prepares afresh.
const reuseWithin = 5 * time.Second

// description is box_fetch's, as the model reads it.
const description = "The box has no network, so packages it needs must be fetched here, on the box host. " +
	"This fetches them for the project in dir, in a container that holds only the project's manifests and reaches only the ecosystem's registries. " +
	"It then writes the updated manifests and lockfile back into the box and fills the box's caches, so the offline step works in the box: " +
	"go mod tidy, npm ci, pnpm install --offline, cargo build --offline or uv sync --offline. " +
	"Use it when an install or build fails for a missing package, before you try to install anything yourself. " +
	"The person is asked as for any tool, unless their rules allow box_fetch. The question shows the commands, the hosts and the manifests' changes, since whatever the box wrote into the manifests leaves this machine, so an allow rule for it is not advised. " +
	"If the person declines, nothing runs. Make one call per ecosystem and project."

// schema is box_fetch's arguments: an object with no key but these, the
// ecosystem required. fetch_id is not in it: only the tool's facts claim
// writes that.
const schema = `{"type":"object","properties":{` +
	`"ecosystem":{"type":"string","description":"The box host's name for the ecosystem, such as go, npm, pnpm, cargo or uv."},` +
	`"dir":{"type":"string","description":"The directory in the box whose project needs the packages: absolute, or relative to the working directory. Default: the working directory."},` +
	`"add":{"type":"array","items":{"type":"string"},"description":"Packages to add, as the package manager spells them, for example golang.org/x/sync@v0.25.0 or lodash@4. Leave it empty to resolve manifests you edited by hand."}` +
	`},"required":["ecosystem"],"additionalProperties":false}`

// New is dax-box. box_fetch is asked for as any tool is, and its facts
// claim prepares the question the person sees, with the commands, hosts
// and manifests' changes. A user's allow rule lets it run unasked, and a
// user's deny turns it off. Without a process box (Env.BoxFetcher is nil)
// the extension offers nothing.
func New() extension.Extension {
	return extension.Extension{
		Name: Name,
		Owns: []string{Tool},
		// An A2A caller cannot use it: its question would go to the caller,
		// another agent, and the fetch sends what the box wrote off this
		// machine, which only the person may agree to.
		PersonOnly: []string{Tool},
		Origins:    extension.Harness(Tool),
		Kit: func(env extension.Env) ([]agentkit.Option, error) {
			f := env.BoxFetcher()
			if f == nil {
				return nil, nil
			}
			return []agentkit.Option{agentkit.WithTools(tool(f, env.ToolEnv().Workspace.Root()))}, nil
		},
	}
}

// args are box_fetch's arguments as the model wrote them, and FetchID, the
// id of a fetch the facts claim prepared for this call.
type args struct {
	Ecosystem string   `json:"ecosystem"`
	Dir       string   `json:"dir,omitempty"`
	Add       []string `json:"add,omitempty"`
	FetchID   string   `json:"fetch_id,omitempty"`
}

// argKeys are the keys box_fetch takes, exactly as written.
var argKeys = []string{"ecosystem", "dir", "add", "fetch_id"}

// claimed is a fetch the facts claim prepared and the tool has not yet run,
// or a prepare that failed: what the person was asked about, the arguments
// it was prepared for, and the order it was prepared in. A failed prepare
// has err set and no prepared fetch.
type claimed struct {
	prepared extension.BoxFetchPrepared
	args     args
	err      error
	seq      uint64
	at       time.Time
	// call is the call it was prepared while deciding
	// (extension.DecidingCall), empty for a reading that named none.
	call string
}

// fetches is the set the claim makes, guarded by mu: the prepared fetches by
// id, which a call the policy allows runs only an id in, taken out as it
// runs, and the prepares that failed, newest last. Both are remembered for
// reuseWithin so every reading of one call's claim agrees.
type fetches struct {
	mu     sync.Mutex
	seq    uint64
	ids    map[string]claimed
	failed []claimed
}

// tool is box_fetch over f, a fetch for the box whose working directory
// is root.
func tool(f extension.BoxFetcher, root string) agenttool.Tool {
	set := &fetches{ids: map[string]claimed{}}
	return agenttool.NewFunc(Tool, description, json.RawMessage(schema),
		func(ctx context.Context, call agenttool.Call) (agenttool.Result, error) {
			a, err := decode(call.Args)
			if err != nil {
				return agenttool.Result{}, err
			}
			text, err := perform(ctx, f, set, a)
			if err != nil {
				return agenttool.Result{}, err
			}
			return agenttool.Text(text), nil
		},
		agenttool.WithAnnotations(agenttool.Annotations{Title: "Fetch packages for the box", OpenWorld: true}),
		agenttool.WithFacts(facts(f, root, set)))
}

// decode reads box_fetch's arguments. The schema is not checked by the
// tool, so the keys are checked here, exactly as written: a key the
// schema does not name is refused, whatever its case, rather than taken
// as the field it would be to the decoder.
func decode(raw json.RawMessage) (args, error) {
	if len(raw) == 0 {
		raw = json.RawMessage("{}")
	}
	var keys map[string]json.RawMessage
	if err := json.Unmarshal(raw, &keys); err != nil {
		return args{}, fmt.Errorf("invalid arguments: want an object with ecosystem, dir and add: %w", err)
	}
	for k := range keys {
		if !slices.Contains(argKeys, k) {
			return args{}, fmt.Errorf("unknown argument %q: box_fetch takes ecosystem, dir and add", k)
		}
	}
	var a args
	if err := json.Unmarshal(raw, &a); err != nil {
		return args{}, fmt.Errorf("invalid arguments: %w", err)
	}
	return a, nil
}

// facts is box_fetch's facts claim over f, for the box whose working
// directory is root. It prepares the fetch the call would run, so the
// question the person is asked shows that fetch's commands, hosts and the
// manifests' changes, and it remembers the prepared fetch in set for the
// run to take. Its Rewrite is the arguments with that fetch's id, so an
// allowed call runs the fetch the question was about; a fetch_id the model
// wrote is replaced.
//
// A prepare that fails is remembered too, for the same arguments, so every
// reading of the claim reports the same failure and nothing runs it: the
// claim's Text says it cannot be prepared and it has no Rewrite. The claim
// reads the box's clone on the box host, the workspace's own host, never
// this machine's files. A prepared fetch the policy refuses is left in set
// until the box finishes (DropFetches) or the bound drops it, since nothing
// runs it.
func facts(f extension.BoxFetcher, root string, set *fetches) func(context.Context, json.RawMessage) (agenttool.Facts, error) {
	return func(ctx context.Context, raw json.RawMessage) (agenttool.Facts, error) {
		a, err := decode(raw)
		if err != nil {
			return agenttool.Facts{}, err
		}
		// The claim writes fetch_id, so the model's is not the call's.
		a.FetchID = ""
		if strings.TrimSpace(a.Ecosystem) == "" {
			return agenttool.Facts{}, errEcosystem
		}
		own, err := json.Marshal(a)
		if err != nil {
			return agenttool.Facts{}, err
		}
		call, _ := extension.DecidingCall(ctx)
		c, ok := set.recent(a, call, time.Now())
		if !ok {
			p, perr := f.PrepareFetch(ctx, prepareOf(root, a))
			if perr != nil {
				set.addFailure(a, call, perr, time.Now())
				return cannotBePrepared(own, perr), nil
			}
			c = claimed{prepared: p, args: a, at: time.Now(), call: call}
			set.add(ctx, f, c)
		}
		if c.err != nil {
			return cannotBePrepared(own, c.err), nil
		}
		a.FetchID = c.prepared.ID
		rewrite, err := json.Marshal(a)
		if err != nil {
			return agenttool.Facts{}, err
		}
		return agenttool.Facts{Calls: []agenttool.FactCall{{Args: own, Text: c.prepared.Question}}, Rewrite: rewrite}, nil
	}
}

// cannotBePrepared is the claim of a call whose fetch could not be prepared:
// its question says so, and it has no rewrite, so nothing can run.
func cannotBePrepared(own json.RawMessage, err error) agenttool.Facts {
	return agenttool.Facts{Calls: []agenttool.FactCall{{Args: own, Text: "box_fetch cannot be prepared: " + err.Error()}}}
}

// errEcosystem is the refusal of a call that names no ecosystem.
var errEcosystem = errors.New("ecosystem is empty: name the box host's ecosystem, such as go, npm, pnpm, cargo or uv")

// prepareOf is the fetch a call prepares: its ecosystem trimmed, and its
// directory resolved against root.
func prepareOf(root string, a args) extension.BoxFetch {
	return extension.BoxFetch{Ecosystem: strings.TrimSpace(a.Ecosystem), Dir: resolveDir(root, a.Dir), Add: a.Add}
}

// add remembers the fetch c prepared, and drops the oldest fetch past
// maxClaims on the box host. A drop that fails is not the call's: the
// fetch was never run, and the box's finish drops it too.
func (s *fetches) add(ctx context.Context, f extension.BoxFetcher, c claimed) {
	var dropped []string
	s.mu.Lock()
	s.seq++
	c.seq = s.seq
	s.ids[c.prepared.ID] = c
	for len(s.ids) > maxClaims {
		oldest, found := "", false
		for id, e := range s.ids {
			if !found || e.seq < s.ids[oldest].seq {
				oldest, found = id, true
			}
		}
		delete(s.ids, oldest)
		dropped = append(dropped, oldest)
	}
	s.mu.Unlock()
	for _, id := range dropped {
		_ = f.DropFetch(context.WithoutCancel(ctx), id)
	}
}

// addFailure remembers that the prepare for a, read while deciding call,
// failed with err at time at, so the claims on a's arguments for that call,
// or within reuseWithin when call is empty, report the same failure.
// Past maxClaims, the oldest failure is forgotten; nothing is on the box
// host to drop for it.
func (s *fetches) addFailure(a args, call string, err error, at time.Time) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.seq++
	s.failed = append(s.failed, claimed{args: a, err: err, seq: s.seq, at: at, call: call})
	if len(s.failed) > maxClaims {
		s.failed = s.failed[len(s.failed)-maxClaims:]
	}
}

// recent is the newest claim still in the set, a prepared fetch or a failed
// prepare, for the arguments a, so every reading of one call's claim names
// the same fetch or the same failure. A reading that names the call it
// decides (call not empty) takes only a claim made for that call, however
// old; one that names none takes one made less than reuseWithin before now
// by another reading that named none.
func (s *fetches) recent(a args, call string, now time.Time) (claimed, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var best claimed
	found := false
	consider := func(c claimed) {
		if !sameArgs(c.args, a) || c.call != call || call == "" && now.Sub(c.at) >= reuseWithin {
			return
		}
		if !found || c.seq > best.seq {
			best, found = c, true
		}
	}
	for _, c := range s.ids {
		consider(c)
	}
	for _, c := range s.failed {
		consider(c)
	}
	return best, found
}

// lastFailure is the error of the newest failed prepare the set remembers
// for the arguments a, whichever call it was read for, nil for none: what
// a call that arrives with no fetch_id is told. The run does not know the
// decision's call, and the newest failure on the same arguments is the
// one its claim most likely met; the call is refused either way.
func (s *fetches) lastFailure(a args) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	for i := len(s.failed) - 1; i >= 0; i-- {
		if sameArgs(s.failed[i].args, a) {
			return s.failed[i].err
		}
	}
	return nil
}

// sameArgs reports whether a and b ask for the same fetch.
func sameArgs(a, b args) bool {
	return a.Ecosystem == b.Ecosystem && a.Dir == b.Dir && slices.Equal(a.Add, b.Add)
}

// take takes the prepared fetch id out of the set, for the call a, and
// returns it. An id the set does not hold is the model's forgery or one
// already run; arguments other than the ones it was prepared for are
// refused, and the fetch stays.
func (s *fetches) take(id string, a args) (extension.BoxFetchPrepared, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	c, ok := s.ids[id]
	if !ok {
		return extension.BoxFetchPrepared{}, errors.New("box_fetch: fetch_id is the tool's own; leave it out")
	}
	if !sameArgs(c.args, a) {
		return extension.BoxFetchPrepared{}, errors.New("box_fetch: the arguments are not the ones fetch_id was prepared for; leave fetch_id out")
	}
	delete(s.ids, id)
	return c.prepared, nil
}

// perform is one box_fetch call that the policy allowed. A call with a
// fetch_id runs the fetch its facts claim prepared. A call without one was
// not claimed with a fetch, so it never prepares one and runs nothing: it is
// refused, naming the failed prepare its claim remembered, if there is one.
// A run's failure is an error.
func perform(ctx context.Context, f extension.BoxFetcher, set *fetches, a args) (string, error) {
	if a.FetchID != "" {
		p, err := set.take(a.FetchID, a)
		if err != nil {
			return "", err
		}
		out, err := f.RunFetch(ctx, p.ID)
		if err != nil {
			return "", err
		}
		return report(p, out), nil
	}
	if err := set.lastFailure(a); err != nil {
		return "", fmt.Errorf("box_fetch: the fetch could not be prepared, so nothing ran: %w", err)
	}
	return "", errors.New("box_fetch: no fetch was prepared for this call, so nothing ran; call box_fetch again")
}

// report is the result of a run the person allowed: whether the download
// ran, what came back and what the caches gained, then the end of the
// download's output when there is any.
func report(p extension.BoxFetchPrepared, o extension.BoxFetchOutcome) string {
	var b strings.Builder
	if o.Failed != "" {
		fmt.Fprintf(&b, "%s exited %d; nothing came back and the caches are unchanged.", o.Failed, o.Exit)
	} else {
		fmt.Fprintf(&b, "Fetched %s for %s: %d command(s) ran.\n", p.Ecosystem, where(p), o.Ran)
		b.WriteString(brought(o.Brought) + "\n")
		fmt.Fprintf(&b, "Caches: %d new, %d kept, %d replaced.\n", o.Copied, o.Kept, o.Replaced)
		b.WriteString("Now run the offline step in the box.")
	}
	if o.Output != "" {
		b.WriteString("\nOutput (last part):\n" + tail(o.Output))
	}
	return b.String()
}

// where names the project a fetch is for: its repository, and the
// directory in it when that is not the root.
func where(p extension.BoxFetchPrepared) string {
	if p.Dir == "" || p.Dir == "." {
		return p.Repo
	}
	return p.Repo + "/" + p.Dir
}

// brought says which manifests came back into the box and how.
func brought(files []extension.BoxFetchedFile) string {
	if len(files) == 0 {
		return "No manifest changed."
	}
	parts := make([]string, len(files))
	for i, f := range files {
		parts[i] = fmt.Sprintf("%s (%s)", f.Path, f.How)
	}
	return "Brought back: " + strings.Join(parts, ", ") + "."
}

// tail is the last outputTail bytes of s, cut to start on a whole
// character.
func tail(s string) string {
	if len(s) <= outputTail {
		return s
	}
	s = s[len(s)-outputTail:]
	for s != "" && !utf8.RuneStart(s[0]) {
		s = s[1:]
	}
	return s
}

// resolveDir is the box directory a call names: dir, absolute or relative to
// the working directory root, or the working directory when dir is empty,
// clean as the box host requires.
func resolveDir(root, dir string) string {
	if dir == "" {
		dir = root
	}
	if !path.IsAbs(dir) {
		dir = path.Join(root, dir)
	}
	return path.Clean(dir)
}
