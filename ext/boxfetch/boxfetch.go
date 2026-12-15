// Package boxfetch is dax-box, the extension of box_fetch: the packages a
// box with no network needs, fetched for the project in the box by the
// place maker's fetch. The person is asked first, since the fetch brings
// what the ecosystem writes back into the box. The tool exists only where
// the session has a BoxFetcher (Env's BoxFetcher is nil otherwise). It is
// built only from what package extension offers any extension.
package boxfetch

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path"
	"slices"
	"strings"

	"github.com/ChristopherDavenport/agentkit"
	"github.com/ChristopherDavenport/agenttool"
	workspace "github.com/ChristopherDavenport/agentworkspace"

	"github.com/ChristopherDavenport/dax/extension"
)

// Name is the extension's name, and so its rules' source:
// extension:dax-box.
const Name = "dax-box"

// Tool is the fetch's tool.
const Tool = "box_fetch"

// description is box_fetch's, as the model reads it.
const description = "The box has no network, so packages it needs must be fetched for it. " +
	"This asks the person, and a fetch container that reaches only the ecosystem's hosts then runs the ecosystem's fetch in a copy of the project. " +
	"The files it changes come back into the box, and so do its caches, so the offline step works in the box: " +
	"go mod tidy, npm ci, pnpm install --offline, cargo build --offline or uv sync --offline. " +
	"Then run that offline step in the box. " +
	"Use it when an install or build fails for a missing package, before you try to install anything yourself. " +
	"The person is asked as for any tool, unless their rules allow box_fetch. The question shows the hosts the fetch reaches, since what the fetch writes into the box leaves this machine, so an allow rule for it is not advised. " +
	"If the person declines, nothing runs. Make one call per ecosystem and project."

// schema is box_fetch's arguments: an object with no key but these, the
// ecosystem required.
const schema = `{"type":"object","properties":{` +
	`"ecosystem":{"type":"string","description":"The box host's name for the ecosystem, such as go, npm, pnpm, cargo or uv."},` +
	`"dir":{"type":"string","description":"The directory of the project whose packages are needed, relative to the project's root. Empty or . is the project itself."},` +
	`"add":{"type":"array","items":{"type":"string"},"description":"Packages to add, as the package manager spells them, for example golang.org/x/sync@v0.25.0 or lodash@4. Leave it empty to resolve manifests you edited by hand."}` +
	`},"required":["ecosystem"],"additionalProperties":false}`

// New is dax-box. box_fetch is asked for as any tool is, and its facts
// claim says what the fetch would reach and what it would bring, so the
// question the person sees shows it. A user's allow rule lets it run
// unasked, and a user's deny turns it off. Without a BoxFetcher the
// extension offers nothing.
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
			return []agentkit.Option{agentkit.WithTools(tool(f))}, nil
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

// tool is box_fetch over f.
func tool(f extension.BoxFetcher) agenttool.Tool {
	return agenttool.NewFunc(Tool, description, json.RawMessage(schema),
		func(ctx context.Context, call agenttool.Call) (agenttool.Result, error) {
			a, err := decode(call.Args)
			if err != nil {
				return agenttool.Result{}, err
			}
			if strings.TrimSpace(a.Ecosystem) == "" {
				return agenttool.Result{}, errEcosystem
			}
			res, err := f.Fetch(ctx, fetchOf(a))
			if err != nil {
				return agenttool.Result{}, err
			}
			return agenttool.Text(report(fetchOf(a), res)), nil
		},
		agenttool.WithAnnotations(agenttool.Annotations{Title: "Fetch packages for the box", OpenWorld: true}),
		agenttool.WithFacts(facts(f)))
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

// facts is box_fetch's facts claim over f: the fetch the call would run,
// planned and not run, so the question shows its hosts. A plan that fails
// is the question too, saying so, and nothing can run it.
func facts(f extension.BoxFetcher) func(context.Context, json.RawMessage) (agenttool.Facts, error) {
	return func(ctx context.Context, raw json.RawMessage) (agenttool.Facts, error) {
		a, err := decode(raw)
		if err != nil {
			return agenttool.Facts{}, err
		}
		if strings.TrimSpace(a.Ecosystem) == "" {
			return agenttool.Facts{}, errEcosystem
		}
		own, err := json.Marshal(a)
		if err != nil {
			return agenttool.Facts{}, err
		}
		plan, err := f.PlanFetch(ctx, fetchOf(a))
		if err != nil {
			return agenttool.Facts{Calls: []agenttool.FactCall{{Args: own, Text: "box_fetch cannot be prepared: " + err.Error()}}}, nil
		}
		return agenttool.Facts{Calls: []agenttool.FactCall{{Args: own, Text: question(plan)}}}, nil
	}
}

// errEcosystem is the refusal of a call that names no ecosystem.
var errEcosystem = errors.New("ecosystem is empty: name the box host's ecosystem, such as go, npm, pnpm, cargo or uv")

// fetchOf is the fetch a call asks for: its ecosystem trimmed, and its
// directory cleaned as the place requires (relative to the project).
func fetchOf(a args) extension.BoxFetch {
	f := extension.BoxFetch{Ecosystem: strings.TrimSpace(a.Ecosystem), Add: a.Add}
	if a.Dir != "" {
		f.Dir = path.Clean(a.Dir)
	}
	return f
}

// question is what the person is asked: the ecosystem's dependencies, the
// directory and packages when there are any, and the hosts the fetch reaches.
func question(p extension.BoxFetchPlan) string {
	var b strings.Builder
	fmt.Fprintf(&b, "fetch %s dependencies", p.Ecosystem)
	if p.Dir != "" && p.Dir != "." {
		fmt.Fprintf(&b, " in %s", p.Dir)
	}
	if len(p.Add) > 0 {
		fmt.Fprintf(&b, ", adding %s", strings.Join(p.Add, ", "))
	}
	if len(p.Hosts) == 0 {
		b.WriteString(", reaching no host")
	} else {
		fmt.Fprintf(&b, ", reaching %s", strings.Join(p.Hosts, ", "))
	}
	return b.String()
}

// report is the result of a fetch the person allowed: what it brought and
// what the caches gained, or why it failed, and what to do next.
func report(f extension.BoxFetch, r workspace.FetchResult) string {
	if r.Failed != "" {
		lines := []string{fmt.Sprintf("The fetch failed: %s (exit %d); nothing came back.", r.Failed, r.Exit)}
		if r.Output != "" {
			lines = append(lines, "Output (last part):\n"+r.Output)
		}
		return strings.Join(lines, "\n")
	}
	if !r.Ran {
		return "Nothing ran."
	}
	where := f.Ecosystem
	if f.Dir != "" && f.Dir != "." {
		where += " in " + f.Dir
	}
	lines := []string{"Fetched " + where + "."}
	if len(r.Files) == 0 {
		lines = append(lines, "No file changed.")
	} else {
		lines = append(lines, "Brought back: "+strings.Join(r.Files, ", "))
	}
	for _, d := range r.Diffs {
		if d.Path == "" {
			lines = append(lines, strings.TrimRight(d.Diff, "\n"))
			continue
		}
		lines = append(lines, "Diff of "+d.Path+":\n"+strings.TrimRight(d.Diff, "\n"))
	}
	for _, c := range r.Caches {
		lines = append(lines, cache(c))
	}
	return strings.Join(append(lines, "Now run the offline step in the box."), "\n")
}

// cache is one cache's line of the report.
func cache(c workspace.FetchCache) string {
	if c.Err != "" {
		return fmt.Sprintf("Cache %s: not brought: %s", c.Name, c.Err)
	}
	line := fmt.Sprintf("Cache %s: %d entries, %d bytes", c.Name, c.Brought, c.Bytes)
	if c.Incomplete {
		line += ", incomplete"
		if len(c.Notes) > 0 {
			line += ": " + strings.Join(c.Notes, "; ")
		}
	}
	return line
}
