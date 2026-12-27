//go:build oldroute

package a2a_test

// What a scripted model reads, and how it waits for a peer's answer: a
// message's call returns at once with a task, so a model that wants the answer
// ends its turn (waiting), and reads it as the call's late result, which the
// scripts take as what the call returned (sentInput).

import (
	"context"
	"regexp"
	"strings"

	"github.com/ChristopherDavenport/openresponses"
)
