package agent

// This file is the place statement a session works in (RFC 0001 §13): the
// statement the session's prompt states and its record's environment entry
// keeps. It is computed once, when the session opens: the statement of the
// box place dax serves in process, whole; over another executor, what it
// serves of its own observed and declared members; and for this machine's
// directory, what the directory is. A made part is the maker's word and only
// a made statement may relax policy, so nothing here is read from the
// workspace's own say beyond what the statement's rules allow.

import (
	"context"
	"fmt"
	"os"
	"slices"

	"github.com/ChristopherDavenport/agentecosystem"
	workspace "github.com/ChristopherDavenport/agentworkspace"
	"github.com/ChristopherDavenport/workspace-mcp/place"
)

// sessionPlace is the place statement of a session whose tools act in ws,
// opened with o. Over an executor, it is what the executor serves, without
// its made members: whatever it says of itself, that it is a box included,
// it is not the maker. On this machine, the made part is the local
// directory's, with the declared ecosystems it names. A workspace that is
// none of these (one the program gave the session, not an executor and not
// local) has no statement, and neither has a session whose made part or
// served part is refused: each refusal is a warning, and that part is left
// out.
//
// An executor whose place is trusted (Workspace.Made) gives the
// session its served statement whole, made members included. With no served
// statement, the place is as it is for any other executor.
func sessionPlace(ctx context.Context, o Options, ws workspace.Workspace) workspace.Place {
	if r := o.reached(); r.connected {
		served := servedPlace(ctx, o.Executor)
		if served != nil && r.made {
			return *served
		}
		var kept workspace.Place
		if served != nil {
			kept = keepServed(*served)
		}
		// Merged with no made part, so a made item of kept's is left out.
		return workspace.MergePlace(workspace.Place{}, kept)
	}
	if l, ok := ws.(*workspace.Local); ok {
		p := localPlace(ctx, l)
		if len(o.ProjectText) > 0 {
			p.ProjectText = append(slices.Clone(p.ProjectText), o.ProjectText...)
		}
		p.Notes = append(p.Notes, o.PlaceNotes...)
		return p
	}
	return workspace.Place{}
}

// servedPlace is the place statement the executor serves, as the executor
// gave it, nil when it serves none or cannot be read: the session goes on
// without it, and says so.
func servedPlace(ctx context.Context, x *Executor) *workspace.Place {
	p, err := x.r.Place(ctx)
	if err != nil {
		fmt.Fprintf(warnings{}, "dax: the executor's place statement is not used: %v\n", err)
		return nil
	}
	return p
}

// keepServed is the part of a served place statement dax keeps: its
// toolchains, and of its ecosystems only the name, the source and what
// detected them. A tampered in-box executor could put text into the prompt
// and the record through any other member (notes, environment names, caches,
// after-fetch steps, made members), so a served statement says no more.
func keepServed(p workspace.Place) workspace.Place {
	out := workspace.Place{Toolchains: p.Toolchains}
	for _, e := range p.Ecosystems {
		out.Ecosystems = append(out.Ecosystems, workspace.Ecosystem{Name: e.Name, Source: e.Source, Detected: e.Detected})
	}
	return out
}

// localPlace is this machine's directory as a place: no isolation, the
// host's network, and a made note that nothing is isolated, so the tools act
// as the user on this machine. The directory is not a mount: nothing here
// bounds the tools' files. Its ecosystems are the ones the directory
// declares, read from its files; nothing is probed, so no toolchain is
// observed.
func localPlace(ctx context.Context, l *workspace.Local) workspace.Place {
	made := workspace.Place{
		Isolation: &workspace.Isolation{Source: workspace.SourceMade, Runtime: workspace.RuntimeNone},
		Network:   &workspace.Network{Source: workspace.SourceMade, Mode: workspace.NetworkHost},
		Notes: []workspace.Note{
			{Source: workspace.SourceMade, Text: "Nothing is isolated: the tools act as your user, on this machine, with its network."},
		},
	}
	st, err := place.Statement(ctx, l, &made, false, nil)
	if err != nil {
		fmt.Fprintf(warnings{}, "dax: this directory's place statement is not used: %v\n", err)
		return workspace.Place{}
	}
	eco, err := agentecosystem.Defaults()
	if err != nil {
		fmt.Fprintf(warnings{}, "dax: the ecosystems the directory declares are not read: %v\n", err)
		return st
	}
	root, err := os.OpenRoot(l.Root())
	if err != nil {
		fmt.Fprintf(warnings{}, "dax: the ecosystems the directory declares are not read: %v\n", err)
		return st
	}
	defer root.Close()
	return workspace.MergePlace(st, workspace.Place{Ecosystems: place.Declared(ctx, root, eco)})
}
