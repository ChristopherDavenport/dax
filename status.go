package dax

import (
	"context"
	"os"
	"os/user"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/ChristopherDavenport/agentconsole/console"
	"github.com/ChristopherDavenport/agentconsole/view"
	"github.com/ChristopherDavenport/agentturn"

	"github.com/ChristopherDavenport/dax/agent"
	"github.com/ChristopherDavenport/dax/tool"
)

// statusSession is what the status line reads of a session: its
// repository, the model it runs next and the window it resolved for
// that model, and its events, after each tool run of which the
// repository is read again.
type statusSession interface {
	Git(ctx context.Context) (tool.Git, error)
	Model() string
	ContextWindow() int64
	Mode() (mode, pending string)
	Subscribe(fn func(context.Context, agentturn.Event) error) func()
	Listening() agent.Listening
}

// statusHost is dax's side of the terminal client's status line
// (console.WithStatus, from the config's status block): the host
// segments user, dir, git, executor, mode and background, the model dax runs next, and
// the window it believes each model has. The git segment is read
// through the session's workspace, cached, and read again after each
// tool run, never as the line is drawn.
type statusHost struct {
	info    frontInfo
	sess    statusSession
	updates chan struct{}
	// kick asks the refresher to read the repository again.
	kick chan struct{}

	mu  sync.Mutex
	git tool.Git
}

func newStatus(info frontInfo, sess statusSession) *statusHost {
	return &statusHost{info: info, sess: sess, updates: make(chan struct{}, 1), kick: make(chan struct{}, 1)}
}

// line is the console's status line: the config's make-up and dax's
// host segments.
func (h *statusHost) line() console.StatusLine {
	l := h.info.Status.Line()
	user := userAtHost()
	dir := view.CleanLine(tildeHome(h.info.Dir, h.info.Executor == "" && h.info.Workspace == ""))
	l.Host = map[string]func() console.Segment{
		"user":       func() console.Segment { return console.Segment{Text: user, Color: h.color("user", "0")} },
		"dir":        func() console.Segment { return console.Segment{Text: dir, Color: h.color("dir", "4")} },
		"git":        h.gitSegment,
		"mode":       h.modeSegment,
		"background": h.backgroundSegment,
		"executor": func() console.Segment {
			if b := elsewhereBanner(h.info); b != "" {
				_, where, _ := strings.Cut(b, ": ")
				return console.Segment{Text: view.CleanLine(where)}
			}
			return console.Segment{Text: "here"}
		},
	}
	l.Model = h.sess.Model
	// The model the session runs has the window it resolved at its
	// last switch; another, the start's or the config's.
	l.Window = func(model string) int {
		if model == h.sess.Model() {
			if w := h.sess.ContextWindow(); w > 0 {
				return int(w)
			}
		}
		return int(h.info.Windows[model])
	}
	l.Updates = h.updates
	return l
}

// gitSegment is the branch, with ± when the tree is dirty: green clean,
// yellow dirty, unless the config colors it; nothing outside a
// repository.
func (h *statusHost) gitSegment() console.Segment {
	h.mu.Lock()
	g := h.git
	h.mu.Unlock()
	color := func(c string) string { return h.color("git", c) }
	switch {
	case !g.Repo:
		return console.Segment{}
	case g.Withheld != "":
		return console.Segment{Text: "git not read: " + view.CleanLine(g.Withheld), Color: color("3")}
	case g.Branch == "":
		return console.Segment{}
	case g.Dirty:
		return console.Segment{Text: view.CleanLine(g.Branch) + " ±", Color: color("3")}
	}
	return console.Segment{Text: view.CleanLine(g.Branch), Color: color("2")}
}

// modeSegment is the permission mode, and the one waiting for the
// run's next turn: magenta for acceptEdits, yellow for dontAsk, red for
// bypassPermissions, unless the config colors it.
func (h *statusHost) modeSegment() console.Segment {
	mode, pending := h.sess.Mode()
	text := mode
	if pending != "" {
		text += " → " + pending
	}
	return console.Segment{Text: view.CleanLine(text), Color: h.color("mode", map[string]string{"acceptEdits": "5", "dontAsk": "3", "bypassPermissions": "1"}[mode])}
}

// backgroundSegment is the count of what may start a run of the
// session's on its own (agent.Session.Listening: open tasks and
// watched sources with consent): "bg 3",
// cyan unless the config colors it, and nothing when none is.
func (h *statusHost) backgroundSegment() console.Segment {
	n := h.sess.Listening().Total()
	if n == 0 {
		return console.Segment{}
	}
	return console.Segment{Text: "bg " + strconv.Itoa(n), Color: h.color("background", "6")}
}

// color is a host segment's own color, def, or "" when the config
// colors the segment, since a host segment's own color comes first.
// The defaults are an agnoster prompt's: user@host on black, the
// directory on blue, the branch green or yellow.
func (h *statusHost) color(name, def string) string {
	if _, ok := h.info.Status.Colors[name]; ok {
		return ""
	}
	return def
}

// refresh reads the repository again and redraws the line when it
// changed. An error keeps what was read before.
func (h *statusHost) refresh(ctx context.Context) {
	g, err := h.sess.Git(ctx)
	if err != nil {
		return
	}
	h.mu.Lock()
	changed := g != h.git
	h.git = g
	h.mu.Unlock()
	if changed {
		h.redraw()
	}
}

// redraw asks the client to draw the line again, dropped when one is
// already waiting.
func (h *statusHost) redraw() {
	select {
	case h.updates <- struct{}{}:
	default:
	}
}

// run reads the repository now and after each tool run, and redraws
// the line at each turn's start and each run's end, when a mode asked
// for during the run comes into force, until ctx ends. With the
// background segment shown it also counts the work in motion every
// backgroundEvery and redraws when the count changed, since work ends on
// its own, between events. It is started only when the line shows git,
// mode or background.
func (h *statusHost) run(ctx context.Context) {
	git := h.info.Status.Shows("git")
	var tick <-chan time.Time
	last := 0
	if h.info.Status.Shows("background") {
		t := time.NewTicker(backgroundEvery)
		defer t.Stop()
		tick = t.C
		last = h.sess.Listening().Total()
	}
	defer h.sess.Subscribe(func(_ context.Context, ev agentturn.Event) error {
		switch ev.(type) {
		case *agentturn.TurnStart:
			h.redraw()
		case *agentturn.ToolEnd, *agentturn.RunEnd:
			h.redraw()
			if git {
				select {
				case h.kick <- struct{}{}:
				default:
				}
			}
		}
		return nil
	})()
	if git {
		h.refresh(ctx)
	}
	for {
		select {
		case <-ctx.Done():
			return
		case <-h.kick:
			h.refresh(ctx)
		case <-tick:
			if n := h.sess.Listening().Total(); n != last {
				last = n
				h.redraw()
			}
		}
	}
}

// backgroundEvery is how often the line counts the background work in
// motion: a count is a few locked reads.
var backgroundEvery = time.Second

// userAtHost is user@host for the user segment: who runs dax, here.
func userAtHost() string {
	name := os.Getenv("USER")
	if u, err := user.Current(); err == nil {
		name = u.Username
	}
	host, _ := os.Hostname()
	host, _, _ = strings.Cut(host, ".")
	return view.CleanLine(name + "@" + host)
}

// tildeHome is dir with this machine's home shown as ~, when the tools
// act here; a path on another machine is shown as it is.
func tildeHome(dir string, here bool) string {
	home, err := os.UserHomeDir()
	if !here || err != nil || home == "" {
		return dir
	}
	if dir == home {
		return "~"
	}
	if rest, ok := strings.CutPrefix(dir, home+string(os.PathSeparator)); ok {
		return "~" + string(os.PathSeparator) + rest
	}
	return dir
}

// liveCacheTTL is console.StatusLine.CacheTTL for the model the
// session runs: cacheTTL of the connection serving it
// (frontInfo.Connection), so after a /model switch to another
// provider the segment counts that provider's lifetime, or hides.
func liveCacheTTL(fi frontInfo) func(model string) time.Duration {
	if fi.Connection == nil {
		return cacheTTL(fi.Provider, fi.CacheTTL)
	}
	return func(model string) time.Duration {
		if f := cacheTTL(fi.Connection(model)); f != nil {
			return f(model)
		}
		return 0
	}
}

// cacheTTL is console.StatusLine.CacheTTL for the session's provider:
// how long the provider keeps a model's prompt cache after the last
// request that read or wrote it, which the cache segment counts down.
// Claude, on anthropic or on vertex (its claude- models), keeps it for
// cache_ttl, an hour unless the config says "5m" (provider.MainCacheTTL); any other model
// gets 0, which hides the segment, since no other provider promises a
// window (OpenAI's automatic cache is kept five to ten minutes, as load
// allows). Every Claude model gets the main conversation's TTL: the
// line is the main conversation's, and subagent_cache_ttl is only the
// sub-agents' own prefixes.
func cacheTTL(provider, ttl string) func(model string) time.Duration {
	d := time.Hour
	if ttl == "5m" {
		d = 5 * time.Minute
	}
	switch provider {
	case "anthropic":
		return func(string) time.Duration { return d }
	case "vertex":
		return func(model string) time.Duration {
			if strings.HasPrefix(model, "claude-") {
				return d
			}
			return 0
		}
	}
	return nil
}

// Herdr's notice when the prompt cache expires while the client is
// idle (console.StatusLine.CacheExpired).
const (
	cacheExpiredTitle = "prompt cache expired"
	cacheExpiredBody  = "the next prompt resends the whole context"
)

// cacheExpired is console.StatusLine.CacheExpired: in a herdr pane, a
// notice there, for a person looking at another pane; nil, which asks
// for nothing, outside one. The client calls it once an expiry.
func cacheExpired(hh *herdrHost) func() {
	if hh == nil {
		return nil
	}
	return func() { hh.Notify(cacheExpiredTitle, cacheExpiredBody) }
}
