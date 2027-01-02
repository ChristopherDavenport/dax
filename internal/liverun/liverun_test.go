package liverun_test

import (
	"testing"

	"github.com/ChristopherDavenport/dax/internal/liverun"
)

func TestASessionIsClaimedByOneAtATime(t *testing.T) {
	release, ok := liverun.Claim("a")
	if !ok || !liverun.Held("a") {
		t.Fatalf("the first claim: %t, held %t", ok, liverun.Held("a"))
	}
	if _, ok := liverun.Claim("a"); ok {
		t.Fatal("a second claim was given while the first holds")
	}
	if other, ok := liverun.Claim("b"); !ok {
		t.Fatal("another session is not claimed")
	} else {
		other()
	}
	release()
	if liverun.Held("a") {
		t.Fatal("held after its release")
	}
	next, ok := liverun.Claim("a")
	if !ok {
		t.Fatal("not claimed again after its release")
	}
	defer next()
	// A release called again does not free another's claim.
	release()
	if !liverun.Held("a") {
		t.Fatal("the first claim's second release freed the next")
	}
}
