package agent

// This file is the names of a session's workspaces and the Workspaces:
// section of its prompt. A session's tools may act on more than one
// machine (a box's, and the one dax runs on, for memory, skills and the
// MCP servers placed there), and with two or more the model is told
// which acts where. It changes nothing about how a tool runs.
//
// Where a tool acts is what dax knows of it, the executor it is bound to,
// the extension that owns it and where the session placed its MCP server,
// never what a server says of itself. With one workspace there is no
// section and no name.

import (
	"context"
	"fmt"
	"net"
	"net/url"
	"os"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"

	"github.com/ChristopherDavenport/agentturn"
	workspace "github.com/ChristopherDavenport/agentworkspace"
	"github.com/ChristopherDavenport/openresponses"

	"github.com/ChristopherDavenport/dax/extension"
	"github.com/ChristopherDavenport/dax/internal/foreign"
)

// hostname is this machine's name; a test sets it.
var hostname = os.Hostname

// machine is one workspace of a session, as the model is told of it.
type machine struct {
	name string
	// props are what is known of it, from the statements dax trusts
	// (place.go): nothing is said where nothing is known.
	props []string
	// shares says its files may be another workspace's: a box's unit,
	// which may mount the project.
	shares bool
}

// boxUnit is an MCP server a box runs in a container of its own, by the
// session's name for it, with what its statement says of its network.
type boxUnit struct {
	name    string
	network []string
}

// workspaces are the session's. Everything but the notes and what was
// asked is set as the session opens and does not change.
type workspaces struct {
	// all are the machines: the working one first, then a box's units, the
	// machine dax runs on when it is another, and the servers workspaces.
	all []machine
	// here is the index of the machine dax runs on, 0 when it is the
	// working one.
	here int
	// units is the index of each box's unit, by its server's name, and
	// beside that of each servers workspace, by where() of it, as its
	// servers' MCPServerInfo.Where has it.
	units, beside map[string]int
	// apart says the working workspace's files are known not to be those
	// of the machine dax runs on.
	apart bool
	// plain are the session's tools but the MCP servers', in order, and at
	// the workspace of each; a tool in no workspace (the loop's own) is not
	// in at.
	plain []string
	at    map[string]int
	// section is the session's prompt's, "" for none, and built the servers
	// it was made with.
	section string
	built   []MCPServerInfo

	mu sync.Mutex
	// notes are what the model is to be told of servers added since.
	notes []addedNote
	// asked are the questions this session's sub-agents put, by the IDs
	// of the calls they are about, so that another agent's cannot pass for
	// one.
	asked map[string]string
}

// addedNote is what the model is told of one server added in the session.
type addedNote struct{ server, text string }

// workspaceName is what a workspace's name is made of, since a name from a
// container, a remote or an executor is that side's text.
var workspaceName = regexp.MustCompile(`^[A-Za-z0-9._-]{1,64}$`)

// maxWorkspaceName is the most bytes of a name, as workspaceName has it.
const maxWorkspaceName = 64

// usableName says n names a workspace: it is of the alphabet, and is no
// word that reads as "this one" wherever it is read.
func usableName(n string) bool {
	if !workspaceName.MatchString(n) {
		return false
	}
	switch strings.ToLower(n) {
	case "local", "host", "localhost":
		return false
	}
	ip := net.ParseIP(n)
	return ip == nil || !ip.IsLoopback()
}

// discovered is the first of candidates, names a machine claims, that a
// workspace may go by, "" when none is.
func discovered(candidates ...string) string {
	if i := slices.IndexFunc(candidates, usableName); i >= 0 {
		return candidates[i]
	}
	return ""
}

// unique is name, workspace-<n> when it is "", with -2, -3 and so on when
// one of taken has it, and no longer for that than a name may be.
func unique(taken []string, n int, name string) string {
	if name == "" {
		name = fmt.Sprintf("workspace-%d", n)
	}
	out := name
	for i := 2; slices.ContainsFunc(taken, func(t string) bool { return strings.EqualFold(t, out) }); i++ {
		suffix := fmt.Sprintf("-%d", i)
		out = name[:min(len(name), maxWorkspaceName-len(suffix))] + suffix
	}
	return out
}

// names are the names the workspaces have.
func (w *workspaces) names() []string {
	out := make([]string, len(w.all))
	for i, m := range w.all {
		out[i] = m.name
	}
	return out
}

// newWorkspaces names the workspaces of a session under o whose tools act
// in ws, with the servers workspaces beside it, the box's units and the
// place statement p.
//
// A box goes by the name dax knows it by (dax-<dir>-<hash>), since dax is
// not told its container's: hostname run inside the box prints something
// else, the container's short id. A container with no such name goes by
// the first 12 characters of its id.
func newWorkspaces(o Options, ws workspace.Workspace, p workspace.Place, beside []ServersBeside, units []boxUnit) *workspaces {
	w := &workspaces{units: map[string]int{}, beside: map[string]int{}, at: map[string]int{}, asked: map[string]string{}}
	d := ws.Descriptor()
	r := o.reached()
	ssh := r.kind == kindSSH
	local := r.here(d)

	// The kind is said where it is dax's own word: ssh's, the box this
	// program serves, or a workspace the program gave.
	var props []string
	switch {
	case ssh:
		props = append(props, "ssh")
	case !r.connected && d.Kind != workspace.KindLocal:
		props = append(props, kindWord(d.Kind))
	case r.made && d.Kind == workspace.KindContainer:
		props = append(props, workspace.KindContainer)
	}
	props = append(props, isolationWords(p)...)
	props = append(props, rootWords(ws.Root())...)
	props = append(props, networkWords(p)...)

	// Names are given in the order of who may be believed: this machine
	// first, then the user's own words, then what another machine claims,
	// so that a name claimed takes the number and this machine's never
	// does.
	var taken []string
	name := func(n int, want string) string {
		got := unique(taken, n, want)
		taken = append(taken, got)
		return got
	}
	// The config's name is the user's word, taken as it is.
	mine := o.WorkspaceName
	if mine == "" {
		h, _ := hostname()
		mine = discovered(h)
	}
	n := 2
	if local {
		n = 1
	}
	mine = name(n, mine)
	besides := make([]string, len(beside))
	for i, b := range beside {
		// The user's own name for it, in their config.
		want := b.Name
		if !workspaceName.MatchString(want) {
			want = ""
		}
		besides[i] = name(3+i, want)
	}
	unitNames := make([]string, len(units))
	for i, u := range units {
		unitNames[i] = name(3+len(beside)+i, discovered(u.name))
	}
	working := mine
	switch {
	case local:
	case ssh:
		working = name(1, discovered(d.Host))
	case d.Kind == workspace.KindContainer:
		// A box's ref is the name dax knows it by; d.Host is the machine
		// its docker is on, not the container.
		working = name(1, discovered(d.Ref, shortID(d.Instance)))
	default:
		working = name(1, discovered(d.Host, d.Ref, urlName(d.Ref), shortID(d.Instance)))
	}

	w.all = []machine{{name: working, props: props}}
	for i, u := range units {
		w.units[u.name] = len(w.all)
		w.all = append(w.all, machine{name: unitNames[i], props: append([]string{"container of its own, beside " + working}, u.network...), shares: true})
	}
	if !local {
		// What dax says of this machine's directory as a place
		// (localPlace).
		w.here = len(w.all)
		w.all = append(w.all, machine{name: mine, props: []string{"not isolated", "network"}})
	}
	for i, b := range beside {
		w.beside[where(b.Workspace)] = len(w.all)
		w.all = append(w.all, machine{name: besides[i]})
	}
	w.apart = ssh || r.made && r.placeMode == workspace.ModeClone
	return w
}

// The properties of a workspace are dax's own words. A value another
// machine or a program gives that is not one dax knows is quoted and cut,
// so that it cannot read as further properties.

// plainRoot is a root written bare: an absolute path of these alone.
var plainRoot = regexp.MustCompile(`^/[A-Za-z0-9._/+~@-]*$`)

// maxValue bounds a value written in a workspace's properties, in bytes.
const maxValue = 200

// unknownValue is v in quotes, cut to maxValue bytes, a cut one saying so.
func unknownValue(v string) string {
	if len(v) > maxValue {
		const mark = "…"
		v = foreign.Cut(v, maxValue-len(mark)) + mark
	}
	return strconv.Quote(v)
}

// rootWords is the root: bare when it is a plain absolute path, else quoted.
func rootWords(root string) []string {
	switch {
	case root == "":
		return nil
	case len(root) <= maxValue && plainRoot.MatchString(root):
		return []string{root}
	}
	return []string{unknownValue(root)}
}

// kindWord is the kind of a workspace a program gave.
func kindWord(kind string) string {
	switch kind {
	case workspace.KindContainer, workspace.KindRemote:
		return kind
	}
	return "kind " + unknownValue(kind)
}

// isolationWords and networkWords are what p says of the isolation and the
// network, nothing where it says nothing.
func isolationWords(p workspace.Place) []string {
	if p.Isolation == nil {
		return nil
	}
	switch p.Isolation.Runtime {
	case "":
		return nil
	case workspace.RuntimeNone:
		return []string{"not isolated"}
	case workspace.RuntimeRunc, workspace.RuntimeRunsc, workspace.RuntimeKata:
		return []string{"isolated"}
	}
	return []string{"isolation " + unknownValue(string(p.Isolation.Runtime))}
}

func networkWords(p workspace.Place) []string {
	if p.Network == nil {
		return nil
	}
	switch p.Network.Mode {
	case "":
		return nil
	case workspace.NetworkNone:
		return []string{"no network"}
	case workspace.NetworkHost:
		return []string{"network"}
	case workspace.NetworkAllow:
		return []string{"network to allowed hosts only"}
	case workspace.NetworkInternal:
		return []string{"internal network only"}
	}
	return []string{"network " + unknownValue(string(p.Network.Mode))}
}

// shortID is the first 12 characters of a container's or sandbox's id.
func shortID(id string) string {
	if len(id) > 12 {
		return id[:12]
	}
	return id
}

// urlName is the host a URL names, "" for what is no URL.
func urlName(ref string) string {
	u, err := url.Parse(ref)
	if err != nil {
		return ""
	}
	return u.Hostname()
}

// serverAt is the index of the workspace the MCP server m acts in, -1 when
// dax does not know it.
func (w *workspaces) serverAt(m MCPServerInfo) int {
	if i, ok := w.units[m.Name]; ok && m.Placement == PlacedOffered {
		return i
	}
	switch m.Placement {
	case PlacedHost, PlacedURL:
		// A server at a URL is reached from the machine dax runs on.
		return w.here
	case PlacedWorkspace, PlacedOffered:
		return 0
	case PlacedServersWorkspace:
		if i, ok := w.beside[m.Where]; ok {
			return i
		}
	}
	// PlacedMade is among these: nothing is said of where its tools act.
	return -1
}

// workspacesView is the workspaces an agent's tools act in: the machines,
// the working one first, and the index of each tool's, -1 for none.
type workspacesView struct {
	all []machine
	at  func(tool string) int
	// apart says, of the tools listed by workspace, that no two of the
	// workspaces they act in are known to share files.
	apart func(groups [][]string) bool
}

// anyShares says a tool acts in one of all whose files may be another's.
func anyShares(all []machine, groups [][]string) bool {
	for i, g := range groups {
		if len(g) > 0 && all[i].shares {
			return true
		}
	}
	return false
}

// main is the view of an agent that works where the session does, over the
// servers given.
func (w *workspaces) main(servers []MCPServerInfo) workspacesView {
	apart := func(groups [][]string) bool { return w.apart && len(w.beside) == 0 && !anyShares(w.all, groups) }
	return workspacesView{all: w.all, apart: apart, at: func(tool string) int {
		if server, ok := serverOfTool(tool); ok {
			i := slices.IndexFunc(servers, func(m MCPServerInfo) bool { return m.Name == server })
			if i < 0 {
				return -1
			}
			return w.serverAt(servers[i])
		}
		if i, ok := w.at[tool]; ok {
			return i
		}
		return -1
	}}
}

// own is the view of a peer whose tools run in a place of its own, called
// name: the tools of the working workspace's sets run there, while an MCP
// server placed in the session's workspace is still the session's.
func (w *workspaces) own(name string, servers []MCPServerInfo) workspacesView {
	main := w.main(servers)
	all := append([]machine{{name: name, props: w.all[0].props}}, w.all...)
	// The place is a copy, apart from both; the session's and this
	// machine's are each listed only where a tool acts.
	apart := func(groups [][]string) bool {
		return len(w.beside) == 0 && !anyShares(all, groups) && (w.apart || len(groups[1]) == 0 || len(groups[w.here+1]) == 0)
	}
	return workspacesView{all: all, apart: apart, at: func(tool string) int {
		i := main.at(tool)
		if _, server := serverOfTool(tool); i < 0 || i == 0 && !server {
			return i
		}
		return i + 1
	}}
}

// used is how many of v's workspaces the tools act in.
func (v workspacesView) used(tools []string) (groups [][]string, n int) {
	groups = make([][]string, len(v.all))
	for _, t := range tools {
		i := v.at(t)
		if i < 0 {
			continue
		}
		if server, ok := serverOfTool(t); ok {
			t = "mcp__" + server + "__*"
		}
		if slices.Contains(groups[i], t) {
			continue
		}
		if len(groups[i]) == 0 {
			n++
		}
		groups[i] = append(groups[i], t)
	}
	return groups, n
}

// render is the section for an agent offered tools, "" when they act in
// fewer than two workspaces.
func (v workspacesView) render(tools []string) string {
	groups, n := v.used(tools)
	if n < 2 {
		return ""
	}
	var b strings.Builder
	b.WriteString("Workspaces:")
	for i, m := range v.all {
		if len(groups[i]) == 0 {
			continue
		}
		b.WriteString("\n- " + m.name)
		// The first is the working one, the reader's own.
		props := strings.Join(m.props, ", ")
		switch {
		case i == 0 && props == "":
			props = "yours"
		case i == 0:
			props = "yours; " + props
		}
		if props != "" {
			b.WriteString(" (" + props + ")")
		}
		b.WriteString(": " + strings.Join(families(groups[i], func(prefix string) bool {
			return !slices.ContainsFunc(tools, func(t string) bool { return strings.HasPrefix(t, prefix) && v.at(t) != i })
		}), ", "))
	}
	b.WriteString("\n\nEach tool acts in the workspace that lists it.\n")
	if v.apart(groups) {
		b.WriteString("Workspaces do not share files: send content, not paths.")
	} else {
		// Whether they share files is not known (a box in rw mode mounts
		// the project), so only what holds of any two is said.
		b.WriteString("A path in one workspace may mean nothing in another: send content, not paths.")
	}
	return b.String()
}

// families is names with each family of two or more, the names that start
// alike up to a "_" (memory_save, memory_search; check, check_status),
// written as one pattern where all says every offered tool with that prefix
// is one of them.
func families(names []string, all func(prefix string) bool) []string {
	stem := func(n string) string {
		s, _, _ := strings.Cut(n, "_")
		return s
	}
	var out []string
	done := map[string]bool{}
	for _, n := range names {
		if strings.HasPrefix(n, "mcp__") {
			out = append(out, n)
			continue
		}
		s := stem(n)
		if done[s] {
			continue
		}
		var members []string
		for _, m := range names {
			if !strings.HasPrefix(m, "mcp__") && stem(m) == s {
				members = append(members, m)
			}
		}
		prefix := s + "_"
		if slices.Contains(members, s) {
			prefix = s
		}
		if len(members) < 2 || !all(prefix) {
			out = append(out, n)
			continue
		}
		done[s] = true
		out = append(out, prefix+"*")
	}
	return out
}

// tools are the session's tools as its section lists them: the plain ones,
// then each server's.
func (w *workspaces) tools(servers []MCPServerInfo) []string {
	out := slices.Clone(w.plain)
	for _, m := range servers {
		out = append(out, "mcp__"+m.Name+"__*")
	}
	return out
}

// bindTools gives the workspaces the session's tools: a's, which act in the
// working one, and those its extensions own that act on the machine dax
// runs on (extension.Extension.MachineTools).
func (w *workspaces) bindTools(a *assembly, exts []extension.Extension) {
	add := func(name string, i int) {
		if _, ok := w.at[name]; ok {
			return
		}
		w.plain, w.at[name] = append(w.plain, name), i
	}
	for _, t := range a.allTools() {
		add(t.Name(), 0)
	}
	for _, e := range exts {
		for _, n := range e.MachineTools {
			add(n, w.here)
		}
	}
}

// boxUnits are the units among the offered servers: a box's, which this
// program serves, run each in a container of its own, apart from the box.
// Any other workspace's offered servers run in that workspace. The network
// is said as the unit's statement makes it, nothing where it makes none;
// reading it starts nothing.
func boxUnits(ctx context.Context, o Options, offered []MCPServer) []boxUnit {
	if !o.boxUnits() {
		return nil
	}
	var out []boxUnit
	for _, m := range offered {
		if m.offeredAs != PlacedOffered {
			continue
		}
		u := boxUnit{name: m.Name}
		if p, err := o.Executor.r.ServerPlace(ctx, m.declared); err == nil && p != nil {
			u.network = networkWords(p.Made())
		}
		out = append(out, u)
	}
	return out
}

// WorkspaceNames implements extension.Env.
func (e *sessionEnv) WorkspaceNames() (working, machine string) {
	all := e.s.spaces.all
	return all[0].name, all[e.s.spaces.here].name
}

// serverList is the session's MCP servers as they are placed now, without
// what Info asks of their sessions.
func (s *Session) serverList() []MCPServerInfo {
	s.serversMu.Lock()
	defer s.serversMu.Unlock()
	return slices.Clone(s.servers)
}

// placeName is the name of the workspace a named cell's place is.
func (w *workspaces) placeName(cell *extension.PlaceCell) string {
	return unique(w.names(), len(w.all)+1, discovered(cell.Name()))
}

// actsIn is the name of the workspace a call of tool acts in, as the agent
// whose place cell is given sees it (nil for one that works where the
// session does): "" when the session has one workspace, or the tool acts in
// none. With two or more every call is named, the working one's too, so
// that no name says nothing.
func (s *Session) actsIn(cell *extension.PlaceCell, tool string) string {
	w := s.spaces
	if w == nil {
		return ""
	}
	servers := s.serverList()
	v := w.main(servers)
	switch {
	case cell != nil && cell.Name() == "":
		// A place dax cannot name, and the session's would be the wrong one.
		return ""
	case cell != nil:
		// A place of its own is a workspace beside the session's.
		v = w.own(w.placeName(cell), servers)
	default:
		if _, n := v.used(w.tools(servers)); n < 2 {
			return ""
		}
	}
	if i := v.at(tool); i >= 0 {
		return v.all[i].name
	}
	return ""
}

// inWorkspace is a question about a call, dax's words of where it acts
// first, before any that a tool or a model wrote.
func inWorkspace(name, question string) string {
	switch {
	case name == "":
		return question
	case question == "":
		return "acts in " + name
	}
	return "acts in " + name + "; " + question
}

// maxAsked bounds the sub-agents' questions remembered.
const maxAsked = 1024

// remember notes the question reason as the one a sub-agent of this session
// put for its call id.
func (w *workspaces) remember(id, reason string) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if len(w.asked) >= maxAsked {
		clear(w.asked)
	}
	w.asked[id] = reason
}

// theirs says the question for call is another agent's own words: one that
// reads as a sub-agent's of this session is taken for it only when that
// sub-agent put it, for that very call, so that another agent cannot pass
// its words for dax's by repeating a question it can guess.
func (s *Session) theirs(call agentturn.AskedCall, reason string) bool {
	if s.spaces == nil || call.Callee == "" {
		return false
	}
	s.spaces.mu.Lock()
	defer s.spaces.mu.Unlock()
	return s.spaces.asked[call.CallID] != reason
}

// nameServers sets MCPServerInfo.Workspace of each of servers, when the
// session's tools act in two or more.
func (s *Session) nameServers(servers []MCPServerInfo) {
	w := s.spaces
	if w == nil {
		return
	}
	v := w.main(servers)
	if _, n := v.used(w.tools(servers)); n < 2 {
		return
	}
	for i := range servers {
		if at := w.serverAt(servers[i]); at >= 0 {
			servers[i].Workspace = w.all[at].name
			servers[i].OwnContainer = w.all[at].shares
		}
	}
}

// noteAdded has the model told where the tools of the server added as name
// act, when the session's tools then act in two or more workspaces. The
// section of the prompt is not rebuilt: its cached prefix holds.
func (s *Session) noteAdded(name string) {
	w := s.spaces
	if w == nil {
		return
	}
	servers := s.serverList()
	v := w.main(servers)
	at := v.at("mcp__" + name + "__*")
	if _, n := v.used(w.tools(servers)); n < 2 || at < 0 {
		return
	}
	text := fmt.Sprintf("[The MCP server %s was added: mcp__%s__* act in %s.", name, name, v.all[at].name)
	if w.section == "" && at != 0 {
		// The model has no list of workspaces: the others are named here.
		others := "Your other tools"
		if s.made.any() {
			others += ", those of the workspaces made in this session aside,"
		}
		text += " " + others + " act in " + v.all[0].name + ". Send content between them, not paths."
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	w.notes = append(w.notes, addedNote{name, text + "]"})
}

// forgetAdded drops the note of a server removed before the model was told.
func (s *Session) forgetAdded(name string) {
	w := s.spaces
	if w == nil {
		return
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	w.notes = slices.DeleteFunc(w.notes, func(n addedNote) bool { return n.server == name })
}

// workspaceNotes takes the notes of the servers added, as developer
// messages for the next turn.
func (s *Session) workspaceNotes() openresponses.Items {
	w := s.spaces
	if w == nil {
		return nil
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	var out openresponses.Items
	for _, n := range w.notes {
		out = append(out, openresponses.DeveloperText(n.text))
	}
	w.notes = nil
	return out
}

// sectionSep is what stands before the section in a prompt.
const sectionSep = "\n\n"

// swapSection is prompt with the session's section, when it holds its exact
// text, replaced by section, and otherwise section after it: a prompt in
// which that text was altered keeps what it has.
func (w *workspaces) swapSection(prompt, section string) string {
	if w.section != "" && strings.Contains(prompt, sectionSep+w.section) {
		if section != "" {
			section = sectionSep + section
		}
		return strings.Replace(prompt, sectionSep+w.section, section, 1)
	}
	if section == "" {
		return prompt
	}
	return strings.TrimSpace(prompt) + sectionSep + section
}

// withWorkspaces is extension.Env.WithWorkspaces.
func (s *Session) withWorkspaces(prompt string, tools []string, cell *extension.PlaceCell) string {
	w := s.spaces
	if w == nil {
		return prompt
	}
	servers := s.serverList()
	v := w.main(servers)
	if cell != nil {
		if cell.Name() == "" {
			// The place is not one dax can name, and the session's section
			// would name the wrong one.
			return w.swapSection(prompt, "")
		}
		v = w.own(w.placeName(cell), servers)
	}
	return w.swapSection(prompt, v.render(tools))
}

// callerPrompt is prompt as an A2A caller's requests carry it: the section
// lists what a caller is offered, without the tools kept to the person.
func (s *Session) callerPrompt(prompt string) string {
	w := s.spaces
	// Only the session's section is replaced, found by its exact text: a
	// prompt without it (a peer's, with its own, or one an input guard
	// altered there) is left as it is.
	if w == nil || w.section == "" || !strings.Contains(prompt, sectionSep+w.section) {
		return prompt
	}
	// Over the servers the section was built with, not those added since.
	tools := slices.DeleteFunc(w.tools(w.built), func(t string) bool { return s.personOnly[t] })
	return w.swapSection(prompt, w.main(w.built).render(tools))
}

// build makes the session's section over its servers as it opens.
func (w *workspaces) build(servers []MCPServerInfo) {
	w.built = slices.Clone(servers)
	w.section = w.main(w.built).render(w.tools(w.built))
}
