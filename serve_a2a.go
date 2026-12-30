package dax

// This file is dax serve --a2a: agentturn's front/a2a mounted beside the
// served session's control, so another agent (a dax with the dax-a2a
// extension, or any A2A client) can call this one. Each A2A context is
// a conversation of its own, run on an agent of its own under the
// served session's configuration (agent.Session.PeerConfig), recorded
// in a dax session of its own (agent.Session.OpenPeer), and never
// written into the served one: one session, one conversation.
//
// The JSON-RPC endpoint and the agent card are behind a token of their
// own, under the principal a2aPrincipal, which the control and the
// store do not take: an A2A caller reaches the agent and nothing else of
// the session, and serve's token does not reach A2A. The
// conversations are kept in a private directory (front/a2a's FileStore),
// so a restart keeps them and their tasks, and one dax serve at a time
// keeps them there.

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/ChristopherDavenport/agentconsole/view"
	"github.com/ChristopherDavenport/agentturn"
	fronta2a "github.com/ChristopherDavenport/agentturn/front/a2a"
	"github.com/ChristopherDavenport/agentturn/session/a2arecord"
	workspace "github.com/ChristopherDavenport/agentworkspace"
	"github.com/a2aproject/a2a-go/a2a"

	"github.com/ChristopherDavenport/dax/agent"
	daxa2a "github.com/ChristopherDavenport/dax/ext/a2a"
	"github.com/ChristopherDavenport/dax/internal/authn"
	"github.com/ChristopherDavenport/dax/internal/config"
	"github.com/ChristopherDavenport/dax/internal/private"
)

// a2aPath is where front/a2a's JSON-RPC is served; the card is at
// a2asrv.WellKnownAgentCardPath.
const a2aPath = fronta2a.ServerPath

// servePrincipal is who holds serve's token, on the control and the
// store; a2aPrincipal is who holds the A2A token, on A2A alone, which
// the record names as the caller of each conversation's runs.
const (
	servePrincipal = "attach"
	a2aPrincipal   = "a2a"
)

// a2aTokenEnv names the variable that holds the A2A token. Without it,
// dax serve --a2a makes one and writes it beside serve's.
const a2aTokenEnv = "DAX_SERVE_A2A_TOKEN"

// a2aPeers is front/a2a over a served session: its server, and the
// conversations it keeps.
type a2aPeers struct {
	sess   *agent.Session
	store  *fronta2a.FileStore
	server *fronta2a.Server
}

// a2aOptions are what serve mounts front/a2a with.
type a2aOptions struct {
	// url is the public base URL the card names (--a2a-url); empty names the
	// origin each request reached.
	url, version string
	// dir is where the conversations are kept.
	dir string
	// tokens map each bearer token to its principal: the A2A token to
	// a2aPrincipal.
	tokens map[string]string
	// escalate puts a call the policy asks about to the caller
	// (front/a2a's WithEscalation), in place of the served session's
	// views.
	escalate bool
}

// newA2APeers builds front/a2a over sess. It holds o.dir until close.
func newA2APeers(ctx context.Context, sess *agent.Session, o a2aOptions) (*a2aPeers, error) {
	store, err := openA2AStore(o.dir)
	if err != nil {
		return nil, err
	}
	// Before anything goes on from a conversation's transcript, it gets the turn
	// that was cut with the last process, as the session's record has it.
	if err := a2arecord.Recover(ctx, sess.Recorder().Store(), store); err != nil && ctx.Err() == nil {
		fmt.Fprintf(os.Stderr, "dax serve: %s\n", view.Clean(err.Error()))
	}
	p := &a2aPeers{sess: sess, store: store}
	opts := []fronta2a.Option{
		fronta2a.WithConversationStore(store),
		// The scheme is named on the card explicitly, whatever front/a2a's
		// default name.
		fronta2a.WithAuthenticator(fronta2a.Authenticator{
			Name:      "bearer",
			Scheme:    a2a.HTTPAuthSecurityScheme{Scheme: "Bearer"},
			Principal: authn.New(o.tokens).Principal,
		}),
		fronta2a.WithRecorderFor(p.recorderFor),
		// A caller's message that names a task still working, held for
		// the background work its run set going, is delivered into that
		// task, as a message to a created peer's working conversation is,
		// rather than refused as the conversation's task in flight.
		fronta2a.WithDeliverWhileBusy(),
		// As a created peer: a task stays open while its agent watches.
		fronta2a.WithHoldForWatches(),
		// The work a caller's agent gave agents it made ends with its task,
		// before their commands are stopped, which they would go on from.
		fronta2a.WithEndedTasks(func(k agentturn.KeptTask) bool { return k.Tool == daxa2a.AgentSendTool }),
	}
	if o.escalate {
		opts = append(opts, fronta2a.WithEscalation())
	}
	p.server, err = fronta2a.NewServer(sess.PeerConfig(), fronta2a.ServerOptions{URL: o.url, Version: o.version}, opts...)
	if err != nil {
		store.Close()
		return nil, fmt.Errorf("dax serve --a2a: %w", err)
	}
	return p, nil
}

// openA2AStore opens the conversations' store in dir, which is made private,
// saying so when others could read it.
func openA2AStore(dir string) (*fronta2a.FileStore, error) {
	if err := private.SecureDir(dir); err != nil {
		return nil, fmt.Errorf("a2a: %w", err)
	}
	store, err := fronta2a.OpenFileStore(dir)
	if errors.Is(err, fronta2a.ErrStoreInUse) {
		return nil, fmt.Errorf("a2a: another dax serve --a2a keeps its conversations in %s; stop it, or serve elsewhere", dir)
	}
	return store, err
}

// checkA2AWorkspace refuses to serve A2A over a workspace, this
// machine's directory, that holds one of own, the person's own files
// (dax's user directory with its memory, learned skills and grants, a
// memory_dir, the session store), or is inside one: a caller's read, grep, glob, ls and
// bash act anywhere in the workspace, and a search from its root, or
// a read-only command the policy allows unasked, would read them. A
// path rule could not hold that (a search of "." walks every
// directory below), so dax does not start: serve from the project's
// directory, or keep those directories out of it. A workspace
// elsewhere (a box, an executor, a served one) is not this machine's
// directory and holds none of them.
func checkA2AWorkspace(ws workspace.Descriptor, own ...string) error {
	// A directory over ssh is checked too: the host may be this machine
	// (ssh://localhost), which nothing here can tell.
	if ws.Kind != workspace.KindLocal || ws.Ref != "" && !config.IsSSHRef(ws.Ref) || ws.Root == "" {
		return nil
	}
	root := resolved(ws.Root)
	for _, p := range own {
		if p == "" {
			continue
		}
		mine := resolved(p)
		switch {
		case within(root, mine):
			return fmt.Errorf("dax serve --a2a: the workspace %s holds %s, which is yours (dax's user directory, memory or sessions): an A2A caller's reads and searches there would reach it; serve from a project directory, or keep it out of the workspace", ws.Root, p)
		case within(mine, root):
			return fmt.Errorf("dax serve --a2a: the workspace %s is inside %s, which is yours (dax's user directory, memory or sessions): an A2A caller's reads and searches there would reach it; serve from a project directory", ws.Root, p)
		}
	}
	return nil
}

// within reports whether p is dir or below it.
func within(dir, p string) bool {
	rel, err := filepath.Rel(dir, p)
	return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) && !filepath.IsAbs(rel)
}

// resolved is p absolute, its links resolved as far as it exists.
func resolved(p string) string {
	if abs, err := filepath.Abs(p); err == nil {
		p = abs
	}
	if real, err := filepath.EvalSymlinks(p); err == nil {
		return real
	}
	return filepath.Clean(p)
}

// recorderFor is front/a2a's RecorderFor: the conversation's run is
// recorded in its session, and its questions name the caller and the
// conversation.
func (p *a2aPeers) recorderFor(ctx context.Context, contextID string, a *agentturn.Agent) (context.Context, func(), error) {
	rec, err := p.record(ctx, contextID)
	if err != nil {
		return nil, nil, err
	}
	who := "caller from outside"
	// a2aPrincipal is whoever holds serve's one token, so it names nobody.
	if principal, ok := fronta2a.PrincipalFrom(ctx); ok && principal != a2aPrincipal {
		who += " (" + principal + ")"
	}
	// The context ID is the caller's to choose: quoted and cut short, it
	// cannot pass for the rest of the question a view is shown.
	conv := contextID
	if len(conv) > 64 {
		conv = conv[:64] + "..."
	}
	rctx, detach, err := rec.Attach(ctx, a, who+", conversation "+strconv.Quote(conv))
	if err != nil {
		return nil, nil, err
	}
	return rctx, func() {
		// What the caller sent into a task that is over goes with it. One cut by
		// serve's end, or waiting on its caller, leaves it for the next run.
		if !errors.Is(context.Cause(ctx), fronta2a.ErrServerClosed) && len(a.State().Pending) == 0 {
			if err := rec.Withdraw(context.WithoutCancel(ctx), a); err != nil {
				fmt.Fprintf(os.Stderr, "dax serve: what a caller sent into a task that is over may reach the conversation's next run: %s\n", view.Clean(err.Error()))
			}
		}
		detach()
	}, nil
}

// record opens the conversation's session for one task: the one the
// store says records it, or a new one, which the store then names.
// Nothing is kept of it after the task but the fold its compaction
// remembers (agent.PeerRecord.Attach), so a conversation costs little
// between its messages. front/a2a runs one task of a conversation at a
// time, so no two open one conversation's session at once, and no lock
// of this process is held across the store's reads and writes.
func (p *a2aPeers) record(ctx context.Context, contextID string) (*agent.PeerRecord, error) {
	id, err := p.store.Session(contextID)
	if err != nil {
		return nil, err
	}
	rec, err := p.sess.OpenPeer(ctx, id)
	if err != nil {
		return nil, fmt.Errorf("the conversation's session: %w", err)
	}
	if id == "" {
		if err := p.store.SetSession(contextID, rec.ID()); err != nil {
			return nil, err
		}
	}
	return rec, nil
}

// close ends A2A's work, for at most drain, so that the ends of its runs are on
// the record before the session closes, and lets go of the directory last: nothing
// this process does writes there after another serve may take it. A run not ended
// within drain is left to the process's exit.
func (p *a2aPeers) close(drain time.Duration) {
	ctx, cancel := context.WithTimeout(context.Background(), drain)
	defer cancel()
	_ = p.server.Close(ctx)
	_ = p.store.Close()
}

// a2aDir is where the conversations of a session are kept: under the
// user's dax directory, one directory per session store (root, as the
// store resolves it), working directory on this machine (host, where
// dax serve was started, so two projects served on one executor image
// are two places) and workspace (its kind, ref and root, so two
// containers with one root are two places), so a restart in the same
// place continues them and one elsewhere does not find sessions its
// store lacks.
func a2aDir(root, host string, ws workspace.Descriptor) string {
	sum := sha256.Sum256([]byte(strings.Join([]string{root, host, ws.Kind, ws.Ref, ws.Root}, "\x00")))
	return filepath.Join(agent.DefaultUserDir(), "a2a", hex.EncodeToString(sum[:8]))
}

// storeRoot is the root of the session's store, resolved, so two
// spellings of one directory are one key: the store's own when it says,
// else flag, the --sessions it was opened from.
func storeRoot(sess *agent.Session, flag string) string {
	root := flag
	if r, ok := sess.Recorder().Store().(interface{ Root() string }); ok {
		root = r.Root()
	}
	if abs, err := filepath.Abs(root); err == nil {
		root = abs
	}
	if real, err := filepath.EvalSymlinks(root); err == nil {
		root = real
	}
	return root
}
