//go:build !linux

package tool

import (
	"encoding/json"
	"errors"

	workspace "github.com/ChristopherDavenport/agentworkspace"
)

// ProcessRef: see process_ref_linux.go; the prototype reaps on Linux only.
type ProcessRef struct{}

func processRef(workspace.Workspace, workspace.Process) (*ProcessRef, bool) { return nil, false }

// ErrNotHere is a ref this machine cannot act on.
var ErrNotHere = errors.New("the process is not on this machine's kernel")

// ReapLost is Linux only in the prototype.
func ReapLost(json.RawMessage, string) (string, error) { return "", ErrNotHere }
