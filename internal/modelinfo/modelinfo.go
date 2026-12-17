// Package modelinfo asks a provider what a model supports, ahead of the
// first request, and fits the reasoning effort a configuration asks for
// to it.
//
// No table of models is kept here: a table lags every release. Each
// vendor that publishes model metadata is asked at run time (Anthropic's
// and Gemini's model endpoints, OpenRouter's catalogue, Ollama's
// /api/show). A vendor that publishes none (OpenAI, a generic Open
// Responses server) describes nothing, and its requests go out as they
// were asked, which is what dax did before this package.
//
// This lives in dax while the shape is being tried; the intent is to
// move Info, Describer and the Streamer to openresponses once it holds.
package modelinfo

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/ChristopherDavenport/openresponses"
)

// Support is a capability that a vendor may or may not report.
type Support int

// Support values. Unknown is the zero value: the vendor did not say.
const (
	Unknown Support = iota
	No
	Yes
)

// Info is what a vendor says about one model. Every field's zero value
// means the vendor did not say.
type Info struct {
	// Model is the name that was described.
	Model string
	// Source names who answered, "openrouter" or "anthropic" say; empty
	// when nobody did.
	Source string
	// Reasons says whether the model reasons at all.
	Reasons Support
	// Images says whether the model takes images as input.
	Images Support
	// Efforts are the reasoning efforts the model accepts, in [Order];
	// "none" is among them when reasoning can be turned off. Nil is
	// unknown, and a request's effort is then sent as asked.
	Efforts []openresponses.ReasoningEffort
	// DefaultEffort is the effort the model runs at when none is sent.
	DefaultEffort openresponses.ReasoningEffort
	// ContextWindow and MaxOutput are token limits; zero is unknown.
	ContextWindow, MaxOutput int64
	// WindowFrom says where ContextWindow came from, for the record:
	// "ollama /api/ps" (the window a loaded model is served at),
	// "ollama num_ctx", "ollama trained length" (the server said
	// nothing else), "flag" or "config" (set by the user); empty is the
	// vendor's own figure, Source's.
	WindowFrom string
}

// Known reports whether any vendor answered for the model.
func (i Info) Known() bool { return i.Source != "" }

// Order ranks the efforts from none to the most. A vendor's effort that
// is not here is left out of Info.Efforts.
var Order = []openresponses.ReasoningEffort{
	openresponses.ReasoningEffortNone,
	openresponses.ReasoningEffortMinimal,
	openresponses.ReasoningEffortLow,
	openresponses.ReasoningEffortMedium,
	openresponses.ReasoningEffortHigh,
	openresponses.ReasoningEffortXHigh,
	"max",
}

func rank(e openresponses.ReasoningEffort) int { return slices.Index(Order, e) }

// sortEfforts keeps the efforts Order knows, once each, in its order.
func sortEfforts(in []openresponses.ReasoningEffort) []openresponses.ReasoningEffort {
	out := make([]openresponses.ReasoningEffort, 0, len(in))
	for _, e := range Order {
		if slices.Contains(in, e) {
			out = append(out, e)
		}
	}
	return out
}

// Fit is the effort to send for a requested one: the request itself
// when the model accepts it or nothing is known, else the accepted
// effort nearest to it, the lower of two equally near. Reasoning asked
// for is never fitted to "none" while the model takes any other effort,
// however near none is. So "none" on a model that always reasons
// becomes its least effort, "low" on one that takes none, high and
// xhigh becomes high, and "low" on one that cannot reason becomes
// "none".
func (i Info) Fit(requested openresponses.ReasoningEffort) openresponses.ReasoningEffort {
	if requested == "" || i.Efforts == nil || slices.Contains(i.Efforts, requested) {
		return requested
	}
	r := rank(requested)
	if r < 0 {
		return requested
	}
	on := slices.ContainsFunc(i.Efforts, func(e openresponses.ReasoningEffort) bool { return e != none && rank(e) >= 0 })
	best, bestDist := requested, len(Order)
	for _, e := range i.Efforts {
		if requested != none && e == none && on {
			continue
		}
		d := rank(e) - r
		if d < 0 {
			d = -d
		}
		if d < bestDist {
			best, bestDist = e, d
		}
	}
	return best
}

// String is one line for the banner: what reasoning the model takes and
// its limits, or "" when nothing is known.
func (i Info) String() string {
	if !i.Known() {
		if i.ContextWindow > 0 {
			return tokens(i.ContextWindow) + " context (" + i.WindowFrom + ")"
		}
		return ""
	}
	var parts []string
	switch {
	case i.Reasons == No:
		parts = append(parts, "no reasoning")
	case len(i.Efforts) > 0:
		on := slices.DeleteFunc(slices.Clone(i.Efforts), func(e openresponses.ReasoningEffort) bool { return e == openresponses.ReasoningEffortNone })
		s := "reasoning "
		switch len(on) {
		case 0:
			s += "off only"
		case 1:
			s += string(on[0])
		default:
			s += string(on[0]) + "–" + string(on[len(on)-1])
		}
		if !slices.Contains(i.Efforts, openresponses.ReasoningEffortNone) && len(on) > 0 {
			s += ", always on"
		}
		parts = append(parts, s)
	case i.Reasons == Yes:
		parts = append(parts, "reasons")
	}
	if i.DefaultEffort != "" {
		parts = append(parts, "default "+string(i.DefaultEffort))
	}
	if i.ContextWindow > 0 {
		w := tokens(i.ContextWindow) + " context"
		if i.WindowFrom != "" {
			w += " (" + i.WindowFrom + ")"
		}
		parts = append(parts, w)
	}
	if i.MaxOutput > 0 {
		parts = append(parts, tokens(i.MaxOutput)+" out")
	}
	return strings.Join(parts, " · ") + " (" + i.Source + ")"
}

// WithWindow is i with the window the user set for model: theirs
// (config) wins, and the flag's over it; a project's (proj) only where
// it is lower than the window that leaves. 0 for each is not set.
func (i Info) WithWindow(user, proj, flag int64) Info {
	if user > 0 {
		i.ContextWindow, i.WindowFrom = user, "config"
	}
	if proj > 0 && (i.ContextWindow == 0 || proj < i.ContextWindow) {
		i.ContextWindow, i.WindowFrom = proj, "project config"
	}
	if flag > 0 {
		i.ContextWindow, i.WindowFrom = flag, "flag"
	}
	return i
}

// MaxCompactBudget is the most CompactBudget gives, in tokens, however
// large the window: past it every request re-reads a context that costs
// more than a summary of it (recorded sessions on 1M-token windows
// spent a fifth of their cache reads above 250k), so a larger window
// folds at this budget unless --compact says otherwise.
const MaxCompactBudget = 250_000

// CompactBudget is the compaction budget the model's context window
// allows: three quarters of it, leaving room for the instructions, the
// tool schemas and the reply, none of which the estimate weighs, and
// no more than MaxCompactBudget. The model's longest output is not
// taken off: dax sends no max_output_tokens, and a vendor may report
// one nearly the window's size. Zero when the window is unknown.
func (i Info) CompactBudget() int { return int(min(i.ContextWindow*3/4, MaxCompactBudget)) }

func tokens(n int64) string {
	switch {
	case n >= 1_000_000 && n%1_000_000 == 0:
		return fmt.Sprintf("%dM", n/1_000_000)
	case n >= 1000:
		return fmt.Sprintf("%dk", n/1000)
	}
	return fmt.Sprint(n)
}

// Describer asks a vendor about a model. An error means the vendor
// could not be asked or does not know the model. The Info beside it is
// what is known of the model all the same, the zero Info for nothing;
// requests are then fitted to that, and sent as they were asked where
// it says nothing.
type Describer interface {
	Describe(ctx context.Context, model string) (Info, error)
}
