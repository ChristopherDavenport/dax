// Package skills is dax-skills, the extension that offers Agent Skills:
// the project's .dax/skills, the user's ~/.dax/skills and the config's
// skills_dirs, through the skill tool, with the catalogue in the system
// prompt. Under --trust-skills a skill the user installed may widen the
// policy with its allowed-tools until the next user message; a
// repository's never does. It is built only from what package
// extension offers any extension.
package skills

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"path"
	"path/filepath"
	"slices"
	"strings"

	"github.com/ChristopherDavenport/agentconsole/toolview"
	"github.com/ChristopherDavenport/agentkit"
	"github.com/ChristopherDavenport/agentpolicy"
	"github.com/ChristopherDavenport/agentskill"
	"github.com/ChristopherDavenport/agenttool"
	"github.com/ChristopherDavenport/agentturn"

	"github.com/ChristopherDavenport/dax/extension"
	"github.com/ChristopherDavenport/dax/internal/private"
	"github.com/ChristopherDavenport/dax/policy"
	"github.com/ChristopherDavenport/dax/tool"
	"github.com/ChristopherDavenport/dax/toolrender"
)

// Name is the extension's name, and so its rules' source:
// extension:dax-skills.
const Name = "dax-skills"

// Options configure dax-skills.
type Options struct {
	// Dirs are the config's skills_dirs. One that does not exist is an
	// error, unlike the project's and the user's directories.
	Dirs []string
	// Trust lets a skill the user installed (under ~/.dax/skills or
	// Dirs) widen the policy with its allowed-tools while the model
	// follows it, until the next user message (--trust-skills).
	Trust bool
}

// readTool is the tool whose asks and denies the skill tool's reads of
// a project's skill are held to: dax-coding's read, by name, as a rule
// names it. Without dax-coding no rule names it, and the hold adds
// nothing.
const readTool = "read"

// New is dax-skills. It owns the skill tool and ships one rule:
// starting a skill runs unasked, since reading one does nothing of
// itself. A read of a file of a project's skill, its instructions
// included, is held to read's asks and denies (HeldTo): the file is
// the repository's, wherever .dax/skills leads in it.
func New(o Options) extension.Extension {
	return extension.Extension{
		Name: Name,
		Owns: []string{agentskill.ToolName, ManageTool},
		// The person's skills are on the machine dax runs on, and the skill
		// tool runs there, the project's read through the workspace.
		MachineTools: []string{agentskill.ToolName, ManageTool},
		// A peer may read a skill when its creator gives it the tool;
		// writing the person's learned skills stays the main
		// conversation's.
		PeerTools: []string{agentskill.ToolName},
		// The learned skills are the person's: an A2A caller is refused
		// skill_manage outright, and reads only installed skills
		// (callerReads).
		PersonOnly: []string{ManageTool},
		Policy:     policy.Rules{Allow: []string{agentskill.ToolName}},
		HeldTo:     map[string][]string{agentskill.ToolName: {readTool}},
		// The skill tools' rows: a read as the skill it read, a write as
		// the skill it wrote.
		Renderers: func(string) toolview.Renderers { return toolrender.Skills() },
		Origins:   extension.Harness(agentskill.ToolName, ManageTool),
		Kit: func(env extension.Env) ([]agentkit.Option, error) {
			// Neither default directory is one the user configured, so
			// either may be absent; the project's comes first and
			// shadows the user's, and the config's come last. Every
			// one is a source, since the kit discovers directories it
			// names before sources and the project's is read through
			// the workspace, which may not be this machine.
			project, ok, refused := projectSkills(env.ToolEnv().Files)
			for _, om := range refused {
				env.Omit(om)
			}
			var sources []agentskill.Source
			if ok {
				sources = append(sources, project)
			}
			user := filepath.Join(env.UserDir(), "skills")
			switch src, err := agentskill.Dir(user); {
			case err == nil:
				sources = append(sources, src)
			case !errors.Is(err, fs.ErrNotExist):
				return nil, fmt.Errorf("skills %s: %w", user, err)
			}
			for _, d := range o.Dirs {
				src, err := agentskill.Dir(d)
				if err != nil {
					return nil, fmt.Errorf("skills %s: %w", d, err)
				}
				sources = append(sources, src)
			}
			// The skills the model writes (skill_manage) come last, so
			// they shadow nothing; the tool refuses a name the others
			// hold anyway. The directory is made, private, so the
			// kit has a catalogue to reload into from the start.
			installed := slices.Clone(sources)
			var learned string
			var manage *manager
			if env.UserDir() != "" {
				learned = LearnedDir(env.UserDir())
				if err := private.SecureDir(learned); err != nil {
					return nil, fmt.Errorf("skills %s: %w", learned, err)
				}
				src, err := agentskill.Dir(learned)
				if err != nil {
					return nil, fmt.Errorf("skills %s: %w", learned, err)
				}
				learned = src.Location
				sources = append(sources, src)
				manage = &manager{
					dir:    LearnedDir(env.UserDir()),
					taken:  func() (*agentskill.Catalog, error) { return agentskill.Discover(installed...) },
					reload: env.ReloadSkills,
				}
			}
			opts := []agentkit.Option{agentkit.WithSkillSources(sources...)}
			if manage != nil {
				opts = append(opts, agentkit.WithTools(manage.tool()), agentkit.WithBeforeToolCall(callerReads(env, manage.taken)))
				// An A2A caller's catalogue, and its sub-agents', leaves
				// the learned skills out: their names and descriptions
				// are the person's as their bodies are (agentkit#129).
				opts = append(opts, agentkit.WithSkillFilter(func(ctx context.Context, sk agentskill.Skill) bool {
					if _, caller := env.Caller(ctx); !caller {
						return true
					}
					return !inside(learned, sk.Location)
				}))
			}
			if ok {
				opts = append(opts, agentkit.WithSkillTool(agentskill.WithFileClaim(projectFileClaim(env.ToolEnv().Files, project.Location))))
			}
			// Only a skill from a directory the user named is trusted:
			// ~/.dax/skills and the config's skills_dirs. A repository's
			// skill is text from the repository; its allowed-tools are
			// withheld like any untrusted rule.
			// The project's is refused by its location before any path
			// on this machine is consulted, since the workspace's paths
			// need not be this machine's.
			//
			// A skill the model wrote is trusted only as the person
			// approved it: its frontmatter's digest in the approvals
			// file (Approve).
			roots := append([]string{user}, o.Dirs...)
			trusted := func(sk *agentskill.Skill) bool {
				switch {
				case ok && inside(project.Location, sk.Location):
					return false
				case learned != "" && inside(learned, sk.Location):
					return approved(env.UserDir(), sk.Name, sk.FrontmatterSHA256())
				}
				return under(roots, sk.Location)
			}
			// The same decision marks the instructions of a skill the
			// person invokes: the person's own text, or not.
			env.OwnSkills(trusted)
			if o.Trust {
				opts = append(opts,
					agentkit.WithSkillGrants(func(sk *agentskill.Skill) agentpolicy.Source {
						return agentpolicy.Source{Name: "skill:" + sk.ListedName(), Path: sk.Location, Trusted: trusted(sk)}
					}),
					agentkit.WithSkillGrantScope(),
					agentkit.WithSkillGrantReport(func(g agentkit.SkillGrant) {
						env.Log("[skill %s: granted %v, refused %d, err %v]", g.Skill, g.Granted, len(g.Refused), g.Err)
					}))
			}
			return opts, nil
		},
	}
}

// under reports whether location, its links resolved, is inside one of
// roots.
func under(roots []string, location string) bool {
	loc := filepath.Clean(location)
	if real, err := filepath.EvalSymlinks(loc); err == nil {
		loc = real
	}
	for _, r := range roots {
		if real, err := filepath.EvalSymlinks(r); err == nil {
			r = real
		}
		if inside(r, loc) {
			return true
		}
	}
	return false
}

// inside reports whether p is dir or below it, both resolved.
func inside(dir, p string) bool {
	rel, err := filepath.Rel(dir, p)
	return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) && !filepath.IsAbs(rel)
}

// The skill library follows the links its file system follows, and a
// skill's catalogue entry goes into the system prompt and its body and
// files to the model, through a tool the policy allows unasked. A
// repository can ship .dax/skills -> ~/, or .dax/skills/x/notes.md ->
// ../../../.env, which the workspace's own confinement would let
// through, being inside the workspace, and the model would then read
// .env without the question read(.env) gets. So the project's skills
// are screened through the session's workspace before they are
// offered: every link below .dax/skills must lead inside it, followed
// through the workspace's file system, and a directory with one that
// does not, or one the workspace cannot follow, is left out whole and
// reported, rather than failing the session or offering part of
// itself. The screening reads the workspace, never this machine: the
// project may be in a container.

// skillsDir is the project's skills directory, as a name in the
// workspace.
const skillsDir = ".dax/skills"

// projectSkills is the project's skills directory as a source over the
// workspace's file system, and whether it can be offered: it leads
// somewhere inside the workspace, and every link below it leads
// inside it. A directory with one link that does not is left out
// whole, and reported.
func projectSkills(files *tool.Files) (src agentskill.Source, ok bool, omitted []agentkit.Omission) {
	ws := files.Workspace()
	fsys := ws.FS()
	shown := path.Join(ws.Root(), skillsDir)
	refuse := func(reason string) (agentskill.Source, bool, []agentkit.Omission) {
		return src, false, []agentkit.Omission{omission(shown, reason)}
	}
	// Lstat is Stat on a file system that cannot read links, and a
	// .dax that is itself a link out fails it: either is refused. A
	// file system that cannot be read (an executor gone, a request
	// timed out) is refused with its error.
	_, err := fs.Lstat(fsys, skillsDir)
	if errors.Is(err, fs.ErrNotExist) {
		return src, false, nil // absent: nothing to offer, nothing to refuse
	}
	if err == nil {
		_, err = fs.Stat(fsys, skillsDir)
	}
	switch {
	case err == nil:
	case errors.Is(err, tool.ErrOutside), errors.Is(err, fs.ErrNotExist):
		return refuse("symbolic link outside the workspace")
	default:
		return refuse(err.Error())
	}
	// Where the directory really is, in the workspace: .dax/skills ->
	// ../real offers real, and what is below it must stay in real.
	real, err := files.Resolve(skillsDir)
	switch {
	case errors.Is(err, tool.ErrLinksUnknown):
		if linked(fsys, ".dax") || linked(fsys, skillsDir) {
			return refuse("symbolic link the workspace cannot follow")
		}
		real = filepath.FromSlash(skillsDir)
	case err != nil:
		return refuse("symbolic link outside the workspace")
	}
	var bad, why string
	fs.WalkDir(fsys, skillsDir, func(p string, d fs.DirEntry, err error) error {
		if err != nil || bad != "" || d.Type()&fs.ModeSymlink == 0 {
			return nil
		}
		// A link must lead inside the skills directory, followed
		// through the workspace, and to something there.
		r, err := files.Resolve(p)
		switch {
		case errors.Is(err, tool.ErrLinksUnknown):
			why = "the workspace cannot follow"
		case err != nil || !inside(real, r):
			why = "outside the skills directory"
		default:
			if _, err := fs.Stat(fsys, p); err != nil {
				why = "to nothing"
			}
		}
		if why != "" {
			bad = path.Join(ws.Root(), p)
		}
		return nil
	})
	if bad != "" {
		return refuse(fmt.Sprintf("holds a symbolic link %s, %s", why, bad))
	}
	sub, err := fs.Sub(fsys, skillsDir)
	if err != nil {
		return refuse(err.Error())
	}
	return agentskill.Source{FS: sub, Location: shown}, true, nil
}

// projectFileClaim is the skill tool's claim of the file a call would
// serve (agentskill.WithFileClaim): for a skill of the project's
// skills directory, at location in the workspace, a read of that file
// by its name in the workspace, .dax/skills/<skill>/<file>, normalised
// and through its links as read's claim is (tool.PathCalls), each
// named as a call of read, so read's asks and denies hold it (HeldTo).
// A call where the workspace cannot read links names a tool no rule
// names, so it asks. A skill the user installed, under ~/.dax/skills or
// skills_dirs, claims nothing more than the call: its files are the
// user's, not the repository's. Which skill is the project's is decided
// by its location before any path on this machine is consulted, as the
// grant's trust is.
func projectFileClaim(files *tool.Files, location string) func(context.Context, *agentskill.Skill, string) ([]agenttool.FactCall, error) {
	return func(_ context.Context, sk *agentskill.Skill, file string) ([]agenttool.FactCall, error) {
		if !inside(location, sk.Location) {
			return nil, nil
		}
		calls, err := tool.PathCalls(files, path.Join(skillsDir, sk.DirName, file))
		if err != nil {
			return nil, err
		}
		for i := range calls {
			if calls[i].Tool == "" {
				calls[i].Tool = readTool
			}
		}
		return calls, nil
	}
}

// linked reports whether name's entry in its directory is a link, read
// from the listing, which says so even where the file system cannot
// read the link.
func linked(fsys fs.FS, name string) bool {
	es, err := fs.ReadDir(fsys, path.Dir(name))
	if err != nil {
		return true // cannot tell: treated as a link, and refused
	}
	for _, e := range es {
		if e.Name() == path.Base(name) {
			return e.Type()&fs.ModeSymlink != 0
		}
	}
	return false
}

func omission(path, reason string) agentkit.Omission {
	return agentkit.Omission{Part: "skills", Source: Name, What: path, Reason: reason}
}

// callerReads is the hook that holds an A2A caller's skill reads, and
// its sub-agents', to the skills installed (taken: the project's, the
// user's and skills_dirs'): one the model wrote for the person, under
// ~/.dax/learned, is the person's own, as their memory is, and is
// refused outright, asking no one.
//
// The catalogue in a caller's instructions leaves a learned skill out
// (agentkit's WithSkillFilter), and the kit's skill tool refuses a
// name it left out; this hook still holds a caller's call to the
// skills installed, whatever the catalogue held.
func callerReads(env extension.Env, taken func() (*agentskill.Catalog, error)) func(context.Context, agentturn.ToolCallInfo) (*agentturn.ToolDecision, error) {
	return func(ctx context.Context, info agentturn.ToolCallInfo) (*agentturn.ToolDecision, error) {
		if info.Call == nil || info.Call.Name != agentskill.ToolName {
			return nil, nil
		}
		if _, caller := env.Caller(ctx); !caller {
			return nil, nil
		}
		args := info.Args
		if len(args) == 0 {
			args = json.RawMessage(info.Call.Arguments)
		}
		var a struct {
			Name string `json:"name"`
		}
		if err := json.Unmarshal(args, &a); err != nil {
			return &agentturn.ToolDecision{Action: agentturn.Block, Reason: "the skill tool's arguments: " + err.Error(), By: agentpolicy.ByPolicy}, nil
		}
		cat, err := taken()
		if err != nil {
			return &agentturn.ToolDecision{Action: agentturn.Block, Reason: "the installed skills could not be read: " + err.Error(), By: agentpolicy.ByPolicy}, nil
		}
		if _, ok := cat.Lookup(a.Name); ok {
			return nil, nil
		}
		return &agentturn.ToolDecision{Action: agentturn.Block, Reason: fmt.Sprintf("%q is not an installed skill: a caller from outside reads only those, never the skills written for the person. %s", a.Name, policy.NoWorkAround), By: agentpolicy.ByPolicy}, nil
	}
}
