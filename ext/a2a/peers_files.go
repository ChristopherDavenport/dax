package a2a

// The files of a peer_send: paths its sender reads, in the workspace the
// sender's read acts in, claimed as read claims them (HeldTo) and sent beside
// the message as A2A file parts (a2atool.ContextWithFiles).

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path"
	"path/filepath"
	"slices"
	"strings"

	"github.com/ChristopherDavenport/agentpolicy"
	"github.com/ChristopherDavenport/agenttool"
	fronta2a "github.com/ChristopherDavenport/agentturn/front/a2a"
	a2atool "github.com/ChristopherDavenport/agentturn/tools/a2a"

	"github.com/ChristopherDavenport/dax/extension"
	"github.com/ChristopherDavenport/dax/tool"
)

// The most the files of one message are.
const (
	maxFiles      = 10
	maxTextFile   = 1 << 20
	maxFilesBytes = 8 << 20
)

// readTool is dax-coding's read, whose asks and denies hold a file sent.
const readTool = "read"

// filesField is peer_send's argument.
const filesField = "files"

// peerFilesCall is the call each file to a configured peer is decided as,
// beside PeerCall. Its subject is "<peer>:<path>": a rule names one file,
// peer_files(staging:docs/x.md), or every file, peer_files(staging:*).
const peerFilesCall = "peer_files"

// matchPeerFiles is a glob over that subject, in which a last ":*" is every
// file to the peer, not the command prefix GlobMatcher reads it as.
func matchPeerFiles(spec string, args json.RawMessage) bool {
	if head, ok := strings.CutSuffix(spec, ":*"); ok {
		spec = head + ":**"
	}
	return agentpolicy.GlobMatcher(nameField)(spec, args)
}

// filePath is a file a call names: the path its sender's files read, the name
// it is sent under, which is relative to the sender's workspace, and what read
// claims of it (tool.PathCalls).
type filePath struct {
	path, name string
	reads      []agenttool.FactCall
}

// senderFiles are the files the loop's agent reads, and the paths it named as
// it reads them: those of the made workspace it was made to work in, else the
// session's, from its working directory. A file reached through a link is
// refused: a rule would be asked of a name that is not the file's. The claim
// and the read each come here, so it is judged again just before the read.
func (c *peerSet) senderFiles(ctx context.Context, named toolList) (*tool.Files, []filePath, error) {
	if len(named) > maxFiles {
		return nil, nil, fmt.Errorf("files: %d named, at most %d", len(named), maxFiles)
	}
	made, holds := "", false
	if nestedKey(c.key) {
		n, read := c.noteOf(), readTool
		if made = n.workspace; made != "" {
			read = "mcp__" + made + "__" + readTool
		}
		holds = slices.Contains(n.held, read)
	} else {
		// An A2A caller too: it is offered the session's tools but the
		// person's alone (agent.PeerConfig), which read is not.
		_, holds = c.env.Tool(readTool)
	}
	if !holds {
		return nil, nil, errors.New("you cannot read files, so you cannot send any")
	}
	files, dir := c.env.ToolEnv().Files, extension.WorkdirFrom(ctx)
	if made != "" {
		var ok bool
		if files, ok = c.env.Workspaces().Files(made); !ok {
			return nil, nil, fmt.Errorf("files: your workspace %s's files cannot be read: it has ended or is being closed", made)
		}
		dir = ""
	}
	out := make([]filePath, 0, len(named))
	for _, p := range named {
		if made != "" && filepath.IsAbs(p) {
			return nil, nil, fmt.Errorf("files: %s: give it relative to your workspace", p)
		}
		if !filepath.IsAbs(p) && p != "" {
			p = path.Join(dir, filepath.ToSlash(p))
		}
		rel, err := files.Rel(p)
		if err != nil {
			return nil, nil, fmt.Errorf("files: %w", err)
		}
		name := filepath.ToSlash(rel)
		if slices.ContainsFunc(out, func(f filePath) bool { return f.name == name }) {
			return nil, nil, fmt.Errorf("files: %s is named twice", name)
		}
		reads, err := tool.PathCalls(files, p)
		if err != nil {
			return nil, nil, fmt.Errorf("files: %w", err)
		}
		// A claim of another path than the file's is where a link leads.
		// Where links cannot be read none is, and the policy asks.
		for _, r := range reads {
			var a struct{ Path string }
			if json.Unmarshal(r.Args, &a) != nil || a.Path != rel {
				return nil, nil, fmt.Errorf("files: %s is reached through a link; name the file it leads to", name)
			}
		}
		out = append(out, filePath{p, name, reads})
	}
	return files, out, nil
}

// readFiles reads the files a message names, each once and no further than its
// limit. On any refusal there are none.
func (c *peerSet) readFiles(ctx context.Context, named toolList) ([]a2atool.File, error) {
	if len(named) == 0 {
		return nil, nil
	}
	files, paths, err := c.senderFiles(ctx, named)
	if err != nil {
		return nil, err
	}
	var out []a2atool.File
	total := 0
	for _, f := range paths {
		limit := maxTextFile
		if tool.ImageType(f.name, nil) != "" {
			limit = tool.MaxImageBytes
		}
		data, err := files.ReadFile(f.path, int64(limit))
		if err != nil {
			return nil, fmt.Errorf("files: %w", err)
		}
		// An image is one by its bytes too; anything else is text or refused.
		mime := tool.ImageType(f.name, data)
		if mime == "" {
			limit = maxTextFile
			if _, ok := fronta2a.FileText(f.name, data); !ok {
				return nil, fmt.Errorf("files: %s is neither text nor an image, and no other kind is sent", f.name)
			}
		}
		if total += len(data); len(data) > limit {
			return nil, fmt.Errorf("files: %s is %d bytes, over the %d-byte limit", f.name, len(data), limit)
		} else if total > maxFilesBytes {
			return nil, fmt.Errorf("files: with %s they are over the %d-byte limit of one message", f.name, maxFilesBytes)
		}
		out = append(out, a2atool.File{Name: f.name, MIME: mime, Data: data})
	}
	return out, nil
}

// fileCalls are what a message's files claim: each path as read claims it, and
// for a configured peer (p, with a claim) a peerFilesCall of each. says is what
// a question about the message to that peer says, the files named.
func (c *peerSet) fileCalls(ctx context.Context, p *peer, named toolList) (calls []agenttool.FactCall, says string, err error) {
	_, paths, err := c.senderFiles(ctx, named)
	if err != nil {
		return nil, "", err
	}
	if p != nil && p.claim != "" {
		names := make([]string, len(paths))
		for i, f := range paths {
			names[i] = f.name
		}
		says = p.claim + " with the files " + quotedNames(names)
	}
	for _, f := range paths {
		for _, r := range f.reads {
			if r.Tool == "" {
				r.Tool = readTool
			}
			calls = append(calls, r)
		}
		if says == "" {
			continue
		}
		args, err := json.Marshal(map[string]string{nameField: p.name + ":" + f.name})
		if err != nil {
			return nil, "", err
		}
		calls = append(calls, agenttool.FactCall{Tool: peerFilesCall, Args: args, Text: says})
	}
	return calls, says, nil
}
