package agent

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/url"
	"slices"
	"strings"

	"github.com/ChristopherDavenport/agentconsole/view"
	"github.com/ChristopherDavenport/agentsession"
	"github.com/ChristopherDavenport/agentsession/cas"
	workspace "github.com/ChristopherDavenport/agentworkspace"

	"github.com/ChristopherDavenport/dax/internal/config"
)

// A session's project is its workspace: where its tools act, as the
// workspace's descriptor names it (kind, ref, root). The header's cwd
// is the root alone, which says nothing of the machine: /work in one
// container and /work in another are different projects, and a
// checkout here is not the same path in the sandbox its tools ran in.
// So every session dax starts records its workspace in its header, and
// with an executor, which address reached it, so that dax sessions list can find
// the project an executor serves without connecting to it.
//
// A member that identifies the run, or says where a setting came from,
// is named dax:<name>; a setting that shapes the requests it sends is
// named dax.<name> (agentsession RFC 0001, Header), the form a reader
// comparing configurations compares, as agenteval does. A session
// recorded before dax v0.0.37 names the identity members dax.<name>
// too, which every reader here still reads (member).
const (
	// headerWorkspace is the header member holding the session's
	// workspace: {"kind", "ref", "root"}, ref left out when empty.
	headerWorkspace = "dax:workspace"
	// headerExecutor is the header member holding, for a session whose
	// tools ran through an executor, {"sha256": hex}: the hash of the
	// address it was reached by (Workspace.Address).
	// The address itself is never written: a session file is exported
	// and shared, and a command line can carry what its user would not
	// want in one.
	headerExecutor = "dax:executor"
	// headerServers is the header member holding, for a session with a
	// servers workspace beside its own (Options.ServersWorkspace), that
	// workspace as its servers were offered by: {"kind", "ref",
	// "servers"}, the form every dax reads; its identity (a served workspace's URL as
	// config.WorkspaceRef writes it, a hub's workspace's
	// config.TunnelRef of its name) and the names of the servers it
	// offered, those the session did not trust among them. Its root is not kept: a
	// servers-only grant is told the served directory's last name
	// alone, and nothing of the session acts there.
	headerServers = "dax:servers_workspace"
	// headerProvider is the name of the provider the session's model
	// is reached through (Options.Provider), which a resume checks: a
	// model's name means nothing to another provider.
	headerProvider = "dax:provider"
	// headerModelEntry is the name of the catalogue entry (Options.Models)
	// the session's model is, absent for a raw id or a session with no
	// catalogue. A resume finds the entry by it, so the session goes on
	// with what the entry now names. A switch that changes the entry or
	// the provider is a custom entry carrying both members (recorded.go).
	headerModelEntry = "dax:model_entry"
	// headerSubagentModel is the model name the session's sub-agents
	// start on (Options.SubagentModel). It is a dax:<name> member and
	// not a dotted setting: it shapes the children's requests, each
	// recorded in the child's own config, and none of this session's.
	// A change is a custom entry carrying the member (subagent.go).
	headerSubagentModel = "dax:subagent_model"
	// headerOrigin marks a session that is not the person's own
	// conversation: "a2a" for an A2A caller's (OpenPeer), which
	// /resume neither lists nor continues (Sessions).
	headerOrigin = "dax:origin"
	// originPeer is headerOrigin's value for an A2A caller's
	// conversation.
	originPeer = "a2a"
	// headerServersNamed holds the servers workspaces by name
	// (servers_workspaces, Options.ServersWorkspaces): an object of
	// headerServers' form by name. It is a member of its own so a dax
	// that knows only headerServers still reads servers_workspace's
	// beside them.
	headerServersNamed = "dax:servers_workspaces"
	// headerProfile is a bare run's: {"bare": true, "left_out": [...]}.
	headerProfile = "dax.profile"
	// headerContext is the context the session started with, the
	// settings that shape each request: {"compact_budget", "window",
	// "bash_max_output", "mcp_max_output", "agents_md_budget",
	// "agents_md_project_budget"}.
	headerContext = "dax.context"
	// headerContextFrom is where headerContext's values came from:
	// {"budget_from", "window_from"}. Not a setting: the same budget
	// set by a flag and by the config file is one configuration.
	headerContextFrom = "dax:context_from"
)

// member is the header member name holds, read under its dotted
// spelling (dax.<name>) too, which a session recorded before dax
// v0.0.37 used for every member.
func member(h agentsession.Header, name string) (json.RawMessage, bool) {
	if raw, ok := h.Extra[name]; ok {
		return raw, true
	}
	raw, ok := h.Extra[dotted(name)]
	return raw, ok
}

// dotted is a dax:<name> member's spelling before dax v0.0.37.
func dotted(name string) string { return strings.Replace(name, "dax:", "dax.", 1) }

// recordedServers is a servers workspace as the header holds it.
type recordedServers struct {
	Kind    string   `json:"kind"`
	Ref     string   `json:"ref,omitempty"`
	Servers []string `json:"servers"`
}

// recordedWorkspace is a workspace as the header holds it.
type recordedWorkspace struct {
	Kind string `json:"kind"`
	Ref  string `json:"ref,omitempty"`
	Root string `json:"root"`
	// Host and Instance are where the workspace was when the session
	// started (agentworkspace RFC 0001 §12): not the project's
	// identity, but what a resume on another machine, or in a new
	// container, is told apart by. A header from before holds neither.
	Host     string `json:"host,omitempty"`
	Instance string `json:"instance,omitempty"`
}

// executorMark is an executor's address as the header holds it.
type executorMark struct {
	SHA256 string `json:"sha256"`
}

// commandAddress is the Workspace.Address of an executor started by the
// program argv[0] with the arguments argv[1:]: the argv, so the command
// line a config file gives as a string and the one it gives as an array are
// one executor when they split alike.
func commandAddress(argv []string) string {
	return addressText(struct {
		Command []string `json:"command"`
	}{argv})
}

// executorCommandID identifies that executor, as the header marks it.
func executorCommandID(argv []string) string { return hashAddress(commandAddress(argv)) }

// urlAddress is the Workspace.Address of an executor serving at endpoint:
// the URL with its scheme and host in lower case and a path of "/"
// dropped, which name the same server.
func urlAddress(endpoint string) string {
	return addressText(struct {
		URL string `json:"url"`
	}{normalURL(endpoint)})
}

// executorURLID identifies that executor, as the header marks it.
func executorURLID(endpoint string) string { return hashAddress(urlAddress(endpoint)) }

// addressText is v, what an address is made of, as a text; "" for one that
// cannot be written.
func addressText(v any) string {
	data, err := json.Marshal(v)
	if err != nil {
		return ""
	}
	return string(data)
}

// hashAddress is the hash an address is recorded as, "" for none.
func hashAddress(address string) string {
	if address == "" {
		return ""
	}
	sum := sha256.Sum256([]byte(address))
	return hex.EncodeToString(sum[:])
}

func addressID(v any) string { return hashAddress(addressText(v)) }

// normalURL is endpoint as it identifies a server: trimmed, its scheme
// and host in lower case, and a path that is only "/" dropped.
func normalURL(endpoint string) string {
	s := strings.TrimSpace(endpoint)
	u, err := url.Parse(s)
	if err != nil || u.Host == "" {
		return s
	}
	u.Scheme, u.Host = strings.ToLower(u.Scheme), strings.ToLower(u.Host)
	if u.Path == "/" {
		u.Path, u.RawPath = "", ""
	}
	return u.String()
}

// recordedContext is the session's context strategy as the header
// records it, so two sessions that differ only in it compare as the
// configurations they were.
type recordedContext struct {
	Budget int   `json:"compact_budget"`
	Window int64 `json:"window,omitempty"`
	// BashMaxOutput and ToolMaxOutput are the caps on a tool's result
	// in force (#172), the defaults included; AgentsMDBudget the
	// AGENTS.md chain's budget and AgentsMDProject the project's own
	// bound on its files, when the chain is read.
	BashMaxOutput   int   `json:"bash_max_output"`
	ToolMaxOutput   int   `json:"mcp_max_output"`
	AgentsMDBudget  int64 `json:"agents_md_budget,omitempty"`
	AgentsMDProject int64 `json:"agents_md_project_budget,omitempty"`
}

// contextOf is the context the header records of a session under o:
// each setting's value in force, a default included.
func contextOf(o Options) recordedContext {
	c := recordedContext{
		Budget: max(o.Compact, 0), Window: o.Window,
		BashMaxOutput: config.DefaultBashMaxOutput, ToolMaxOutput: config.DefaultToolMaxOutput,
	}
	if o.BashMaxOutput > 0 {
		c.BashMaxOutput = o.BashMaxOutput
	}
	if o.ToolMaxOutput > 0 {
		c.ToolMaxOutput = o.ToolMaxOutput
	}
	if o.AgentsMD {
		c.AgentsMDBudget = agentsMDBudget(o.AgentsMDBudget)
		c.AgentsMDProject = max(o.AgentsMDProjectBudget, 0)
	}
	return c
}

// recordedContextFrom is where the recorded context's values came
// from, a member of its own (headerContextFrom).
type recordedContextFrom struct {
	BudgetFrom string `json:"budget_from"`
	WindowFrom string `json:"window_from,omitempty"`
}

// recordedProfile is a bare run's profile as the header records it:
// what it left out of the user's own sources.
type recordedProfile struct {
	Bare    bool     `json:"bare"`
	LeftOut []string `json:"left_out"`
}

// extras are the header members dax records of a new session: its
// workspace, and the address of the executor its tools run through.
func (s *Session) extras() map[string]json.RawMessage {
	return extrasOf(s.opts, s.identity(), s.beside, s.serverNames)
}

// extrasOf are the header members of a session under o whose project
// is d, with the servers workspaces beside it and the names of the offered
// servers.
func extrasOf(o Options, d workspace.Descriptor, beside []ServersBeside, names []offeredName) map[string]json.RawMessage {
	out := map[string]json.RawMessage{}
	if ws, err := json.Marshal(recordedWorkspace{Kind: d.Kind, Ref: d.Ref, Root: d.Root, Host: d.Host, Instance: d.Instance}); err == nil {
		out[headerWorkspace] = ws
	}
	// The provider and entry the session starts on, as New puts them in
	// force: a catalogue entry's when the model is one, else the
	// session's provider.
	provider, entry := o.Provider, ""
	if e := o.startEntry(); e != nil {
		provider, entry = e.Provider, e.Name
	}
	if provider != "" {
		if p, err := json.Marshal(provider); err == nil {
			out[headerProvider] = p
		}
	}
	if entry != "" {
		if m, err := json.Marshal(entry); err == nil {
			out[headerModelEntry] = m
		}
	}
	if o.SubagentModel != "" {
		if m, err := json.Marshal(o.SubagentModel); err == nil {
			out[headerSubagentModel] = m
		}
	}
	if ex := o.Executor; ex != nil && ex.addr != "" {
		if mark, err := json.Marshal(executorMark{SHA256: ex.addr}); err == nil {
			out[headerExecutor] = mark
		}
	}
	if raw, err := json.Marshal(contextOf(o)); err == nil {
		out[headerContext] = raw
	}
	if raw, err := json.Marshal(recordedContextFrom{BudgetFrom: budgetFrom(o), WindowFrom: o.WindowFrom}); err == nil {
		out[headerContextFrom] = raw
	}
	if o.Bare != nil {
		if raw, err := json.Marshal(recordedProfile{Bare: true, LeftOut: o.Bare}); err == nil {
			out[headerProfile] = raw
		}
	}
	one, named := recordServers(beside)
	if one != nil {
		out[headerServers] = one
	}
	if named != nil {
		out[headerServersNamed] = named
	}
	if raw := serverNamesRecord(names); raw != nil {
		out[headerServerNames] = raw
	}
	return out
}

// ServersBeside is a servers workspace as a session's header records
// it: its name (config.ServersName for servers_workspace), its identity
// (kind and ref; the root is not kept) and the servers it offered, trusted
// or not, by the names it knows them by.
type ServersBeside struct {
	Name      string
	Workspace workspace.Descriptor
	Servers   []string
}

// recordServers is the header members of the servers workspaces l:
// servers_workspace's (named config.ServersName) as {"kind", "ref",
// "servers"} for headerServers, and the named ones as an object of
// those by name for headerServersNamed; nil for none.
func recordServers(l []ServersBeside) (one, named json.RawMessage) {
	rec := func(b ServersBeside) recordedServers {
		servers := b.Servers
		if servers == nil {
			servers = []string{}
		}
		return recordedServers{Kind: b.Workspace.Kind, Ref: b.Workspace.Ref, Servers: servers}
	}
	m := map[string]recordedServers{}
	for _, b := range l {
		if b.Name == config.ServersName {
			one, _ = json.Marshal(rec(b))
			continue
		}
		m[b.Name] = rec(b)
	}
	if len(m) > 0 {
		named, _ = json.Marshal(m)
	}
	return one, named
}

// ServersWorkspacesOf is the servers workspaces a session's header
// records, in the order of their names, servers_workspace's (named
// config.ServersName) among them; none for a session that had none.
func ServersWorkspacesOf(h agentsession.Header) []ServersBeside {
	var out []ServersBeside
	var one recordedServers
	if raw, ok := member(h, headerServers); ok && json.Unmarshal(raw, &one) == nil && one.Kind != "" {
		out = append(out, ServersBeside{Name: config.ServersName, Workspace: workspace.Descriptor{Kind: one.Kind, Ref: one.Ref}, Servers: one.Servers})
	}
	var many map[string]recordedServers
	if raw, ok := member(h, headerServersNamed); ok && json.Unmarshal(raw, &many) == nil {
		for n, r := range many {
			if r.Kind == "" || n == config.ServersName {
				continue
			}
			out = append(out, ServersBeside{Name: n, Workspace: workspace.Descriptor{Kind: r.Kind, Ref: r.Ref}, Servers: r.Servers})
		}
	}
	slices.SortFunc(out, func(a, b ServersBeside) int { return strings.Compare(a.Name, b.Name) })
	return out
}

// ServersWorkspaceOf is the servers workspace a session's header
// records (Options.ServersWorkspace), by its kind and ref, and the
// servers it offered; false for a session that had none.
//
// With several (servers_workspaces) it is the first by name; see
// ServersWorkspacesOf.
func ServersWorkspaceOf(h agentsession.Header) (workspace.Descriptor, []string, bool) {
	l := ServersWorkspacesOf(h)
	if len(l) == 0 {
		return workspace.Descriptor{}, nil, false
	}
	return l[0].Workspace, l[0].Servers, true
}

// recordedIn is the workspace a header records, and whether it records
// one.
func recordedIn(h agentsession.Header) (workspace.Descriptor, bool) {
	raw, ok := member(h, headerWorkspace)
	if !ok {
		return workspace.Descriptor{}, false
	}
	var w recordedWorkspace
	if err := json.Unmarshal(raw, &w); err != nil || w.Kind == "" {
		return workspace.Descriptor{}, false
	}
	return workspace.Descriptor{Kind: w.Kind, Ref: w.Ref, Root: w.Root, Host: w.Host, Instance: w.Instance}, true
}

// workspaceOf is the workspace a header records, or, for a session
// recorded before dax wrote one, this machine at its cwd.
func workspaceOf(h agentsession.Header) workspace.Descriptor {
	if d, ok := recordedIn(h); ok {
		return d
	}
	return workspace.Descriptor{Kind: workspace.KindLocal, Root: h.CWD}
}

// sameProject says whether a and b are one project, the identity
// dax sessions list, memory and the MCP trust go by: kind, ref and root. A
// descriptor's host and instance say where it is now, not which
// project it is.
func sameProject(a, b workspace.Descriptor) bool {
	return a.Kind == b.Kind && a.Ref == b.Ref && a.Root == b.Root
}

// identity is the workspace the session's project is known by: the
// header's dax:workspace, dax sessions list, memory, the MCP trust and the saved
// grants go by it. It is the workspace's descriptor, but for an
// executor that names its project beside its ref (a box's name beside
// the image digest the env entry records, `dax execute --project`).
func (s *Session) identity() workspace.Descriptor { return s.ws.Descriptor() }

// sameWorkspace says whether a and b are one file system: one project,
// on one machine and one instance where both name them. A header from
// before dax recorded host and instance names neither, and compares as
// one project.
func sameWorkspace(a, b workspace.Descriptor) bool {
	same := func(x, y string) bool { return x == "" || y == "" || x == y }
	return sameProject(a, b) && same(a.Host, b.Host) && same(a.Instance, b.Instance)
}

// placed names a workspace for the resume warning: where, and its
// host and instance when it names them, so a move between machines on
// one path reads as one. It is for a person to read, cleaned as where is.
func placed(d workspace.Descriptor) string {
	w := where(d)
	if d.Host != "" {
		w += " on " + d.Host
	}
	if d.Instance != "" {
		w += " (instance " + d.Instance + ")"
	}
	return view.CleanLine(w)
}

// where names a workspace for a line a person reads: this machine's as its
// root alone, any other as its kind, its ref and its root ("container
// box:/work"). It is cleaned and on one line, since a far side reports its
// root, and more; it identifies nothing.
func where(d workspace.Descriptor) string {
	w := d.Root
	switch {
	case d.Kind == workspace.KindLocal && d.Ref == "":
	case config.IsSSHRef(d.Ref):
		w = d.Ref + ":" + d.Root
	default:
		w = d.Kind
		if d.Ref != "" {
			w += " " + d.Ref
		}
		w += ":" + d.Root
	}
	return view.CleanLine(w)
}

// List returns the sessions recorded under root whose tools acted in
// dir, newest first: those whose header records that workspace on this
// machine, and those recorded before dax wrote one whose cwd is dir. A
// session whose tools ran in another executor is not one of them, even
// when the executor's root is the same path; ListExecutor finds those.
// A --box place's sessions are not among them: ListWorkspaces, given the
// place's ref, lists those. An empty dir lists every session.
func List(ctx context.Context, root, dir string) ([]agentsession.Summary, error) {
	listed, err := ListWorkspaces(ctx, root, dir, "")
	var sums []agentsession.Summary
	for _, l := range listed {
		sums = append(sums, l.Summary)
	}
	return sums, err
}

// Listed is a session List found, with the workspace it is listed by:
// its own, or its parent's for a sub-session.
type Listed struct {
	agentsession.Summary
	Workspace workspace.Descriptor
}

// ListWorkspaces is List, each session with the workspace it is listed
// by, so a caller can say where a session's tools acted. With placeRef,
// the ref of the --box place made over dir (its project's box name,
// which the caller computes), it also lists the sessions whose workspace
// is that place: a container with that ref. An empty placeRef lists no
// place; an empty dir lists every session and ignores it.
func ListWorkspaces(ctx context.Context, root, dir, placeRef string) ([]Listed, error) {
	if !cas.IsStore(root) {
		return nil, nil
	}
	store, err := readOnly(root)
	if err != nil {
		return nil, err
	}
	defer store.Close()
	if dir == "" {
		return listKept(ctx, store, agentsession.ListFilter{WithNames: true}, nil)
	}
	here := workspace.Descriptor{Kind: workspace.KindLocal, Root: dir}
	if placeRef == "" {
		return listKept(ctx, store, agentsession.ListFilter{CWD: dir, WithNames: true}, func(_ string, d workspace.Descriptor) bool {
			return sameProject(d, here)
		})
	}
	// A place's sessions record the place's own directory as their cwd,
	// not dir, so the store's cwd filter would drop them: the cwd is
	// checked here instead, for this machine's sessions alone. The store
	// reads every header either way. Names are read for the kept sessions
	// alone (fillNames): a store scans every session's entries for a name.
	listed, err := listKept(ctx, store, agentsession.ListFilter{}, func(cwd string, d workspace.Descriptor) bool {
		return (cwd == dir && sameProject(d, here)) || (d.Kind == workspace.KindContainer && d.Ref == placeRef)
	})
	return listed, errors.Join(err, fillNames(ctx, store, listed))
}

// fillNames gives each listed session its name (Summary.Name), which a
// store reads only by scanning each session's entries, so a listing that
// keeps few of them does not ask for it up front. It asks for the names
// of the sessions in each distinct directory the listed ones record, and
// copies each by session ID, so a store scans those directories' sessions
// alone. A session the store names nothing keeps none. The order of listed
// is kept. It stops at the first error of a store's listing, with the names
// it had.
func fillNames(ctx context.Context, store agentsession.Store, listed []Listed) error {
	var err error
	done := make(map[string]bool)
	for _, l := range listed {
		cwd := l.Header.CWD
		if done[cwd] {
			continue
		}
		done[cwd] = true
		names := make(map[string]string)
		for sum, e := range store.List(ctx, agentsession.ListFilter{CWD: cwd, WithNames: true}) {
			if e != nil {
				err = errors.Join(err, e)
				break
			}
			names[sum.Header.ID] = sum.Name
		}
		for i := range listed {
			if listed[i].Header.CWD == cwd {
				listed[i].Name = names[listed[i].Header.ID]
			}
		}
	}
	return err
}

// ListExecutor returns the sessions of the project an executor started
// by argv serves, as CommandWorkspace would start it, without starting it:
// the workspace the latest session reached by that command recorded,
// and every session recorded in that workspace, newest first, whichever
// address reached it. A command no recorded session used lists
// nothing, and the descriptor is zero. Sessions recorded before dax
// wrote the address are not found.
//
// The address stands for the machine it reached last: one that has
// since led to another (a tunnel pointed at another box) lists the
// latest one's project, and the others are still opened by ID.
func ListExecutor(ctx context.Context, root string, argv []string) (workspace.Descriptor, []agentsession.Summary, error) {
	return listExecutor(ctx, root, executorCommandID(argv))
}

// ListExecutorURL is ListExecutor for an executor serving at endpoint,
// as URLWorkspace reaches it.
func ListExecutorURL(ctx context.Context, root, endpoint string) (workspace.Descriptor, []agentsession.Summary, error) {
	return listExecutor(ctx, root, executorURLID(endpoint))
}

// ListWorkspaceURL returns the sessions of the project a workspace
// served at baseURL holds (`dax workspace`, reached by --workspace),
// without dialing it: the workspace the latest session recorded in a
// remote workspace at that URL names, its root the served root, and
// every session recorded in that workspace, newest first. A URL no
// recorded session used lists nothing, and the descriptor is zero.
// URLs are compared as config.WorkspaceRef writes them, the identity
// --workspace records, so spellings of one address are one; a URL
// stands for whatever serves there last, as an executor's address does.
// A workspace that dialled a session's hub (workspace.hub) is listed by
// the ref its tunnel records, config.TunnelRef of its name, which no
// served workspace's URL can be.
func ListWorkspaceURL(ctx context.Context, root, baseURL string) (workspace.Descriptor, []agentsession.Summary, error) {
	var none workspace.Descriptor
	if !cas.IsStore(root) {
		return none, nil, nil
	}
	store, err := readOnly(root)
	if err != nil {
		return none, nil, err
	}
	defer store.Close()
	ref := config.WorkspaceRef(baseURL)
	var (
		ws      workspace.Descriptor
		found   bool
		scanErr error
	)
	// The store lists newest first, so the first is the latest.
	for sum, err := range store.List(ctx, agentsession.ListFilter{}) {
		if err != nil {
			scanErr = err
			break
		}
		if d, ok := recordedIn(sum.Header); ok && d.Kind == workspace.KindRemote && config.WorkspaceRef(d.Ref) == ref {
			ws, found = d, true
			break
		}
	}
	if !found {
		return none, nil, scanErr
	}
	sums, err := listIn(ctx, store, agentsession.ListFilter{CWD: ws.Root, WithNames: true}, &ws)
	return ws, sums, errors.Join(scanErr, err)
}

func listExecutor(ctx context.Context, root, id string) (workspace.Descriptor, []agentsession.Summary, error) {
	var none workspace.Descriptor
	if !cas.IsStore(root) {
		return none, nil, nil
	}
	store, err := readOnly(root)
	if err != nil {
		return none, nil, err
	}
	defer store.Close()
	// The store lists newest first, so the first is the latest. A
	// session recorded before dax v0.0.37 names the executor under the
	// member's dotted spelling, so the headers are matched here rather
	// than by the store's filter on one name.
	var (
		ws      workspace.Descriptor
		found   bool
		scanErr error
	)
	for sum, err := range store.List(ctx, agentsession.ListFilter{}) {
		if err != nil {
			scanErr = err
			break
		}
		raw, ok := member(sum.Header, headerExecutor)
		var mark executorMark
		if !ok || json.Unmarshal(raw, &mark) != nil || mark.SHA256 != id {
			continue
		}
		if d, ok := recordedIn(sum.Header); ok {
			ws, found = d, true
			break
		}
	}
	if !found {
		return none, nil, scanErr
	}
	sums, err := listIn(ctx, store, agentsession.ListFilter{CWD: ws.Root, WithNames: true}, &ws)
	return ws, sums, errors.Join(scanErr, err)
}

// listIn is the sessions f keeps, and of those, when in is not nil,
// the ones whose workspace is in. A sub-agent's session records only
// its parent's cwd, so it is in its parent's workspace when its parent
// is listed beside it, as it always is, since the two share the cwd.
// It stops at the first error, with what it listed.
func listIn(ctx context.Context, store agentsession.Store, f agentsession.ListFilter, in *workspace.Descriptor) ([]agentsession.Summary, error) {
	var keep func(string, workspace.Descriptor) bool
	if in != nil {
		keep = func(_ string, d workspace.Descriptor) bool { return sameProject(d, *in) }
	}
	listed, err := listKept(ctx, store, f, keep)
	var out []agentsession.Summary
	for _, l := range listed {
		out = append(out, l.Summary)
	}
	return out, err
}

// listKept is the sessions f keeps whose header cwd and workspace keep
// accepts (every session when keep is nil), each with that workspace. A
// session's workspace is its header's, or, for a sub-session that
// records none, its parent's, as far as the parents in the store reach.
// Each carries its name only when f asks for names (WithNames). It stops
// at the first error, with what it listed.
func listKept(ctx context.Context, store agentsession.Store, f agentsession.ListFilter, keep func(cwd string, d workspace.Descriptor) bool) ([]Listed, error) {
	var all []agentsession.Summary
	var err error
	for sum, e := range store.List(ctx, f) {
		if e != nil {
			err = e
			break
		}
		all = append(all, sum)
	}
	byID := make(map[string]agentsession.Header, len(all))
	for _, s := range all {
		byID[s.Header.ID] = s.Header
	}
	of := func(h agentsession.Header) workspace.Descriptor {
		// The depth bounds a chain a damaged store made into a loop.
		for range 64 {
			if d, ok := recordedIn(h); ok {
				return d
			}
			p, ok := byID[h.ParentSession]
			if h.SpawnedBy == "" || !ok {
				break
			}
			h = p
		}
		return workspaceOf(h)
	}
	var out []Listed
	for _, s := range all {
		d := of(s.Header)
		if keep == nil || keep(s.Header.CWD, d) {
			out = append(out, Listed{Summary: s, Workspace: d})
		}
	}
	return out, err
}
