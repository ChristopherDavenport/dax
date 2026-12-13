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
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/ChristopherDavenport/agentkit"
	"github.com/ChristopherDavenport/agenttool"

	"github.com/ChristopherDavenport/dax/extension"
	"github.com/ChristopherDavenport/dax/policy"
)

// Name is the extension's name, and so its rules' source:
// extension:dax-box.
const Name = "dax-box"

// Tool is the fetch's tool.
const Tool = "box_fetch"

// outputTail is the most of a download's output the result shows: the
// end of it, where the failure is.
const outputTail = 8 << 10

// description is box_fetch's, as the model reads it.
const description = "The box has no network, so packages it needs must be fetched here, on the box host. " +
	"This fetches them for the project in dir, in a container that holds only the project's manifests and reaches only the ecosystem's registries. " +
	"It then writes the updated manifests and lockfile back into the box and fills the box's caches, so the offline step works in the box: " +
	"go mod tidy, npm ci, pnpm install --offline, cargo build --offline or uv sync --offline. " +
	"Use it when an install or build fails for a missing package, before you try to install anything yourself. " +
	"The person is asked every time and sees the manifests' changes, since whatever the box wrote into them leaves this machine. " +
	"If the person declines, or nobody can answer, nothing runs. Make one call per ecosystem and project."

// schema is box_fetch's arguments: an object with no key but these, the
// ecosystem required.
const schema = `{"type":"object","properties":{` +
	`"ecosystem":{"type":"string","description":"The box host's name for the ecosystem, such as go, npm, pnpm, cargo or uv."},` +
	`"dir":{"type":"string","description":"The directory in the box whose project needs the packages: absolute, or relative to the working directory. Default: the working directory."},` +
	`"add":{"type":"array","items":{"type":"string"},"description":"Packages to add, as the package manager spells them, for example golang.org/x/sync@v0.25.0 or lodash@4. Leave it empty to resolve manifests you edited by hand."}` +
	`},"required":["ecosystem"],"additionalProperties":false}`

// New is dax-box. box_fetch is allowed: what it does is decided by the
// person, who is asked about the manifests' changes on every call, so
// the rule asks no more. A user's deny of it turns the tool off. Without
// a process box (Env.BoxFetcher is nil) the extension offers nothing.
func New() extension.Extension {
	return extension.Extension{
		Name: Name,
		Owns: []string{Tool},
		// An A2A caller cannot use it: its question would go to the caller,
		// another agent, and the fetch sends what the box wrote off this
		// machine, which only the person may agree to.
		PersonOnly: []string{Tool},
		Policy:     policy.Rules{Allow: []string{Tool}},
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

// args are box_fetch's arguments as the model wrote them.
type args struct {
	Ecosystem string   `json:"ecosystem"`
	Dir       string   `json:"dir,omitempty"`
	Add       []string `json:"add,omitempty"`
}

// argKeys are the keys box_fetch takes, exactly as written.
var argKeys = []string{"ecosystem", "dir", "add"}

// tool is box_fetch over f, a fetch for the box whose working directory
// is root.
func tool(f extension.BoxFetcher, root string) agenttool.Tool {
	return agenttool.NewFunc(Tool, description, json.RawMessage(schema),
		func(ctx context.Context, call agenttool.Call) (agenttool.Result, error) {
			a, err := decode(call.Args)
			if err != nil {
				return agenttool.Result{}, err
			}
			text, err := fetch(ctx, f, root, a)
			if err != nil {
				return agenttool.Result{}, err
			}
			return agenttool.Text(text), nil
		},
		agenttool.WithAnnotations(agenttool.Annotations{Title: "Fetch packages for the box", OpenWorld: true}))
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

// fetch is one box_fetch call: prepare the fetch, ask the person, then run
// it or drop it. Only a yes runs anything. A person who declines, and a
// question nobody could answer, are results, not errors, and the prepared
// fetch is dropped in both.
func fetch(ctx context.Context, f extension.BoxFetcher, root string, a args) (string, error) {
	eco := strings.TrimSpace(a.Ecosystem)
	if eco == "" {
		return "", errors.New("ecosystem is empty: name the box host's ecosystem, such as go, npm, pnpm, cargo or uv")
	}
	p, err := f.PrepareFetch(ctx, extension.BoxFetch{Ecosystem: eco, Dir: resolveDir(root, a.Dir), Add: a.Add})
	if err != nil {
		return "", err
	}
	ans, ok := answer(ctx, p.Question)
	switch {
	case !ok:
		return dropped(ctx, f, p.ID, nobodyText), nil
	case ans.Action == agenttool.ActionAccept:
		// Run below.
	case ans.Action == agenttool.ActionDecline:
		return dropped(ctx, f, p.ID, refusedText(ans.Note)), nil
	default:
		return dropped(ctx, f, p.ID, nobodyText), nil
	}
	out, err := f.RunFetch(ctx, p.ID)
	if err != nil {
		return "", err
	}
	return report(p, out), nil
}

// nobodyText is the result when no one could answer the question.
const nobodyText = "Nobody could answer the question, so nothing ran."

// refusedText is the result when the person declined, with what they said.
func refusedText(note string) string {
	text := "The person refused the fetch, so nothing ran."
	if n := strings.TrimSpace(note); n != "" {
		text += " The person said: " + strconv.Quote(n) + "."
	}
	return text
}

// answer puts the question q to the person through the call's elicitor. ok
// is false when there is none, or the question was not answered at all.
func answer(ctx context.Context, q string) (agenttool.Answer, bool) {
	elicit, ok := agenttool.ElicitorFrom(ctx)
	if !ok {
		return agenttool.Answer{}, false
	}
	ans, err := elicit(ctx, agenttool.Elicitation{Message: q})
	if err != nil {
		return agenttool.Answer{}, false
	}
	return ans, true
}

// dropped drops the prepared fetch id and returns text as the result. The
// drop runs even when the call's context has ended, since that is when a
// fetch nobody answered is left behind; a drop that fails is noted in the
// result, not fatal.
func dropped(ctx context.Context, f extension.BoxFetcher, id, text string) string {
	if err := f.DropFetch(context.WithoutCancel(ctx), id); err != nil {
		text += fmt.Sprintf("\nThe prepared fetch could not be dropped: %v", err)
	}
	return text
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
