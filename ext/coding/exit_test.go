package coding

import (
	"errors"
	"testing"

	"github.com/ChristopherDavenport/dax/extension"
	"github.com/ChristopherDavenport/dax/tool"
)

// A background process's exit is delivered under background-exit, with
// the process's id as the ref, its command and the start call's id beside.
func TestAnExitDeliveryNamesTheStartCall(t *testing.T) {
	for _, tc := range []struct {
		name   string
		notice tool.ExitNotice
		ref    string
		call   string
	}{
		{"a started process", tool.ExitNotice{ID: 3, Command: "make   watch", Status: 0, Call: "call_7"}, "3", "call_7"},
		{"a process with no start call", tool.ExitNotice{ID: 4, Command: "sleep 9", Err: errors.New("killed"), Status: 137}, "4", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var got []extension.Delivery
			exitDelivery(func(d extension.Delivery) error {
				got = append(got, d)
				return nil
			})(tc.notice)
			if len(got) != 1 {
				t.Fatalf("delivered %d, want 1", len(got))
			}
			d := got[0]
			if d.Trigger.Kind != ExitTrigger || d.Trigger.Source != "background" || d.Trigger.Ref != tc.ref {
				t.Errorf("trigger = %+v, want background-exit from background ref %q", d.Trigger, tc.ref)
			}
			if d.Trigger.Extra["call"] != tc.call {
				t.Errorf("extra call = %v, want %q", d.Trigger.Extra["call"], tc.call)
			}
			if d.Trigger.Extra["command"] == "" {
				t.Errorf("extra command missing: %+v", d.Trigger.Extra)
			}
		})
	}
}
