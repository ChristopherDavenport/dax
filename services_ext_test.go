package dax

import (
	"testing"

	"github.com/ChristopherDavenport/dax/ext/boxservice"
)

// dax-service is selected only for a box session whose host config has services.
func TestTheServiceExtensionIsSelectedOnlyWithServices(t *testing.T) {
	for _, on := range []bool{true, false} {
		var p program
		exts, err := p.selected(choice{BoxServices: on})
		if err != nil {
			t.Fatal(err)
		}
		if got := hasExtension(exts, boxservice.Name); got != on {
			t.Errorf("services %v: dax-service selected %v", on, got)
		}
	}
}
