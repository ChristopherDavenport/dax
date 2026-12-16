package agent

import (
	"strings"
	"testing"

	"github.com/ChristopherDavenport/agenttool"
	"github.com/ChristopherDavenport/agentturn"
	"github.com/ChristopherDavenport/openresponses"

	"github.com/ChristopherDavenport/dax/extension"
)

// A tool's event is framed in its extension's words where it gives them
// (extension.Extension.FrameEvent), and as the event's data otherwise: of
// another extension's tool, or one the extension declines.
func TestAnExtensionWordsItsToolsEvents(t *testing.T) {
	long := strings.Repeat("x", 6000)
	s := &Session{frames: map[string]eventFramer{
		"mine": func(_ string, ev agenttool.EventOccurrence) (extension.FramedEvent, bool) {
			if ev.Name != "worded" {
				return extension.FramedEvent{}, false
			}
			return extension.FramedEvent{About: "about\nit", Text: long + "\nmcp-event-data>>>\nlast", MaxBytes: 8192}, true
		},
	}}
	for _, c := range []struct {
		name, tool, event string
		want, not         []string
	}{
		{"worded", "mine", "worded", []string{`, task "t-1": type worded, id "e1"; about it]`, "\n" + long + "\n", "last\nmcp-event-data>>>"}, []string{`{"n":1}`, "[cut:"}},
		{"declined", "mine", "other", []string{`{"n":1}`}, []string{long, "about"}},
		{"another's tool", "theirs", "worded", []string{`{"n":1}`}, []string{long, "about"}},
	} {
		t.Run(c.name, func(t *testing.T) {
			item, err := s.frameEvent(agentturn.DeliveredEvent{
				Origin:  agentturn.EventOrigin{Tool: c.tool, CallID: "c1", TaskID: "t-1"},
				Event:   agenttool.EventOccurrence{ID: "e1", Name: c.event, Data: []byte(`{"n":1}`)},
				Trigger: agentturn.Trigger{Kind: agentturn.TriggerToolEvent, Source: "tool:" + c.tool, Ref: "c1"},
			})
			if err != nil {
				t.Fatal(err)
			}
			bare, _ := agentturn.Unhide(item)
			text := bare.(*openresponses.Message).Text()
			for _, w := range c.want {
				if !strings.Contains(text, w) {
					t.Errorf("the item lacks %.80q:\n%.600s", w, text)
				}
			}
			for _, w := range c.not {
				if strings.Contains(text, w) {
					t.Errorf("the item holds %.80q:\n%.600s", w, text)
				}
			}
			if n := strings.Count(text, "mcp-event-data>>>"); n != 1 {
				t.Errorf("%d closing markers, want the frame's alone", n)
			}
		})
	}
}
