package box

// This file is what the box host tells a session of the box it made.

import workspace "github.com/ChristopherDavenport/agentworkspace"

// Envelope is a unit as the session and its record see it: what it
// runs, what files it has and what it can reach, and the names of its
// secrets, never their values.
type Envelope struct {
	Name     string   `json:"name"`
	Kind     string   `json:"kind"`
	Image    string   `json:"image"`
	Runtime  string   `json:"runtime"`
	Files    string   `json:"files"`
	Internet string   `json:"internet"`
	Allow    []string `json:"allow,omitempty"`
	Secrets  []string `json:"secrets,omitempty"`
	// Guard is the workspace's git guard when one was asked for: GuardOn
	// ("on: .git read-only"), or why there is none ("none: not a git
	// repository").
	Guard string `json:"guard,omitempty"`
	// Place is the unit's made place statement (place.go).
	Place *workspace.Place `json:"place,omitempty"`
}

// BoxInfo is what the box host tells the session it resolved, in its
// answer to the handshake, under the executor's capability as "box":
// the profile and each unit's envelope.
type BoxInfo struct {
	Profile string     `json:"profile"`
	Units   []Envelope `json:"units"`
}

// InfoOf is r as the session is told it, made under w: the workspace
// unit's guard is w's, and an MCP unit is made with none.
func InfoOf(r Resolved, w Where) (BoxInfo, error) {
	info := BoxInfo{Profile: r.Profile}
	ws, err := envelopeOf(r.Workspace, w)
	if err != nil {
		return BoxInfo{}, err
	}
	info.Units = append(info.Units, ws)
	w.Guard = nil
	for _, s := range r.Units {
		e, err := envelopeOf(s, w)
		if err != nil {
			return BoxInfo{}, err
		}
		info.Units = append(info.Units, e)
	}
	return info, nil
}

// envelopeOf is s as the session sees it, made under w.
func envelopeOf(s Settings, w Where) (Envelope, error) {
	e := Envelope{Name: s.Unit, Kind: s.Kind, Image: s.Image, Runtime: s.Runtime, Files: s.Files.String(), Internet: s.Rules.Internet, Allow: s.Rules.Allow}
	e.Secrets = sortedNames(s.Secrets)
	if len(e.Secrets) == 0 {
		e.Secrets = nil
	}
	p, err := PlaceOf(s, w)
	if err != nil {
		return Envelope{}, err
	}
	e.Place = &p
	return e, nil
}
