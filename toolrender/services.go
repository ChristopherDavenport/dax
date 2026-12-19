package toolrender

import (
	"encoding/json"
	"fmt"
	"strings"

	"github.com/ChristopherDavenport/agentconsole/toolview"
	"github.com/ChristopherDavenport/agentconsole/view"
)

// Services are the renderers of dax-service's tools: services as one line a service
// (name, state, ports, starts), service_logs as the service's name and its text, and
// service_restart as the name and the state it reached.
func Services() toolview.Renderers {
	return toolview.Renderers{"services": servicesRenderer{}, "service_logs": serviceLogsRenderer{}, "service_restart": serviceRestartRenderer{}}
}

// serviceState is one service as the tools' results give it.
type serviceState struct {
	Name        string `json:"name"`
	State       string `json:"state"`
	Expose      []int  `json:"expose"`
	Starts      int    `json:"starts"`
	ExitCode    *int   `json:"exit_code"`
	OutOfMemory bool   `json:"out_of_memory"`
	Health      string `json:"health"`
}

// line is "name  state  :8080 :5432  starts 2", and for a service that is not ready
// what is known of why: its exit code, that it ran out of memory, its last health line.
func (s serviceState) line() string {
	out := clipTo(s.Name, 40) + "  " + clipTo(s.State, 20)
	if len(s.Expose) > 0 {
		var ports []string
		for _, p := range s.Expose {
			ports = append(ports, fmt.Sprintf(":%d", p))
		}
		out += "  " + strings.Join(ports, " ")
	}
	out += fmt.Sprintf("  starts %d", s.Starts)
	if s.State != "ready" {
		if s.ExitCode != nil {
			out += fmt.Sprintf("  exit %d", *s.ExitCode)
		}
		if s.OutOfMemory {
			out += "  out of memory"
		}
		if h := strings.TrimSpace(s.Health); h != "" {
			out += "  " + clipTo(lineOne(h), 60)
		}
	}
	return out
}

func lineOne(s string) string {
	if i := strings.IndexByte(s, '\n'); i >= 0 {
		return s[:i]
	}
	return s
}

func (s serviceState) style() toolview.Role {
	if s.State == "ready" {
		return toolview.Dim
	}
	return toolview.Error
}

type servicesRenderer struct{}

func (servicesRenderer) Head(c view.Call) (toolview.Line, bool) {
	if !fits(c.Schema) {
		return nil, false
	}
	return toolview.Line{toolview.S(toolview.Plain, "services")}, true
}

func (servicesRenderer) Body(c view.Call, expanded bool) ([]toolview.Line, bool) {
	if msg, failed := failure(c); failed {
		return errorLines(msg, expanded), true
	}
	if c.State != view.CallEnded {
		return nil, false
	}
	var r struct {
		Services []serviceState `json:"services"`
	}
	if json.Unmarshal([]byte(c.Output), &r) != nil {
		return firstLineBody(c, expanded)
	}
	if len(r.Services) == 0 {
		return []toolview.Line{dim("· no services")}, true
	}
	var out []toolview.Line
	for _, s := range r.Services {
		out = append(out, toolview.Line{toolview.S(s.style(), s.line())})
	}
	return out, true
}

type serviceLogsRenderer struct{}

func (serviceLogsRenderer) Head(c view.Call) (toolview.Line, bool) {
	a := parseArgs(c.Args)
	if !fits(c.Schema, "name", "tail_bytes", "cursor") || a.str("name") == "" {
		return nil, false
	}
	return toolview.Line{toolview.S(toolview.Plain, "service_logs "), toolview.S(toolview.Emphasis, clipTo(a.str("name"), 40))}, true
}

func (serviceLogsRenderer) Body(c view.Call, expanded bool) ([]toolview.Line, bool) {
	if msg, failed := failure(c); failed {
		return errorLines(msg, expanded), true
	}
	if c.State != view.CallEnded {
		return nil, false
	}
	var r struct {
		Text      string `json:"text"`
		Truncated bool   `json:"truncated"`
	}
	if json.Unmarshal([]byte(c.Output), &r) != nil {
		return firstLineBody(c, expanded)
	}
	if strings.TrimSpace(r.Text) == "" {
		return []toolview.Line{dim("· no output")}, true
	}
	if expanded {
		out := toolview.Text(toolview.Plain, r.Text)
		if r.Truncated {
			out = append([]toolview.Line{dim("· older output left out")}, out...)
		}
		return out, true
	}
	ls := lines(r.Text)
	out := []toolview.Line{{toolview.S(toolview.Plain, clip(ls[len(ls)-1]))}}
	if len(ls) > 1 {
		out = append(out, more(len(ls)-1))
	}
	return out, true
}

type serviceRestartRenderer struct{}

func (serviceRestartRenderer) Head(c view.Call) (toolview.Line, bool) {
	a := parseArgs(c.Args)
	if !fits(c.Schema, "name") || a.str("name") == "" {
		return nil, false
	}
	return toolview.Line{toolview.S(toolview.Plain, "service_restart "), toolview.S(toolview.Emphasis, clipTo(a.str("name"), 40))}, true
}

func (serviceRestartRenderer) Body(c view.Call, expanded bool) ([]toolview.Line, bool) {
	if msg, failed := failure(c); failed {
		return errorLines(msg, expanded), true
	}
	if c.State != view.CallEnded {
		return nil, false
	}
	var r struct {
		Service serviceState `json:"service"`
		Note    string       `json:"note"`
	}
	if json.Unmarshal([]byte(c.Output), &r) != nil || r.Service.Name == "" {
		// A restart runs as a task where there is one: it answers in a sentence until it ends.
		return firstLineBody(c, expanded)
	}
	out := []toolview.Line{{toolview.S(r.Service.style(), r.Service.line())}}
	if r.Note != "" {
		out = append(out, dim(clip(r.Note)))
	}
	return out, true
}

// servicesLine is the one line a check's result gives its run's services: web ready,
// db ended (exit 1); "" for none.
func servicesLine(list []struct {
	Name        string `json:"name"`
	State       string `json:"state"`
	ExitCode    *int   `json:"exit_code"`
	OutOfMemory bool   `json:"out_of_memory"`
}) string {
	var parts []string
	for _, s := range list {
		p := clipTo(s.Name, 40) + " " + clipTo(s.State, 20)
		switch {
		case s.ExitCode != nil:
			p += fmt.Sprintf(" (exit %d)", *s.ExitCode)
		case s.OutOfMemory:
			p += " (out of memory)"
		}
		parts = append(parts, p)
	}
	if len(parts) == 0 {
		return ""
	}
	return "services: " + strings.Join(parts, ", ")
}
