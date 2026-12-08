//go:build linux

package tool

// Round 12 prototype (Q4): what a background process's started record
// must carry so a resumed session can find and end it after the dax that
// ran it was killed, and the reaping itself. Linux and workspace.Local
// only: the ref names a process group on this machine's kernel.

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"reflect"
	"strconv"
	"strings"
	"syscall"
	"time"

	workspace "github.com/ChristopherDavenport/agentworkspace"

	"github.com/ChristopherDavenport/dax/internal/taskref"
)

// The background tool is the producer of "process" work: it reaps what
// its started record names (the RFC's TaskResumer, given the ref).
func init() {
	taskref.Register("process", func(_ context.Context, ref json.RawMessage, host string) (string, error) {
		return ReapLost(ref, host)
	})
}

// ProcessRef is what a started record names of a process so that a
// later dax can end it: the group the workspace put it in (agentworkspace
// starts each process as the leader of its own group, Setpgid), and
// what tells that group from a later one with the same number: the
// leader's start time and the kernel's boot. Host is the workspace's
// Descriptor().Host, so a session resumed on another machine leaves it.
type ProcessRef struct {
	Kind  string `json:"kind"` // "local-pgid"
	Host  string `json:"host,omitempty"`
	Boot  string `json:"boot"`
	PGID  int    `json:"pgid"`
	Start uint64 `json:"start"` // the leader's start, clock ticks after boot (proc_pid_stat(5) field 22)
}

// processRef reads p's ref, when ws is a workspace.Local on this
// kernel. agentworkspace's Process has no pid, so the prototype reads
// localProcess.cmd by reflection: the API change it stands for is a
// Process method that returns a durable ref (see the notes).
func processRef(ws workspace.Workspace, p workspace.Process) (*ProcessRef, bool) {
	d := ws.Descriptor()
	if d.Kind != workspace.KindLocal {
		return nil, false
	}
	v := reflect.ValueOf(p)
	if v.Kind() != reflect.Pointer || v.Elem().Kind() != reflect.Struct {
		return nil, false
	}
	cmd := v.Elem().FieldByName("cmd")
	if !cmd.IsValid() || cmd.IsNil() {
		return nil, false
	}
	proc := cmd.Elem().FieldByName("Process")
	if !proc.IsValid() || proc.IsNil() {
		return nil, false
	}
	pid := int(proc.Elem().FieldByName("Pid").Int())
	st, ok := statOf(pid)
	if !ok {
		return nil, false
	}
	boot, err := bootID()
	if err != nil {
		return nil, false
	}
	return &ProcessRef{Kind: "local-pgid", Host: d.Host, Boot: boot, PGID: st.pgrp, Start: st.start}, true
}

func bootID() (string, error) {
	b, err := os.ReadFile("/proc/sys/kernel/random/boot_id")
	return strings.TrimSpace(string(b)), err
}

type pstat struct {
	pid, pgrp int
	start     uint64
	state     byte
}

func statOf(pid int) (pstat, bool) {
	b, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/stat")
	if err != nil {
		return pstat{}, false
	}
	return parsePstat(pid, b)
}

// parsePstat reads proc_pid_stat(5): after the name in parentheses, the
// state (3), parent (4), group (5), and the start time (22).
func parsePstat(pid int, b []byte) (pstat, bool) {
	i := bytes.LastIndexByte(b, ')')
	if i < 0 {
		return pstat{}, false
	}
	f := strings.Fields(string(b[i+1:]))
	if len(f) < 20 {
		return pstat{}, false
	}
	pg, err1 := strconv.Atoi(f[2])
	st, err2 := strconv.ParseUint(f[19], 10, 64)
	if err1 != nil || err2 != nil {
		return pstat{}, false
	}
	return pstat{pid: pid, pgrp: pg, start: st, state: f[0][0]}, true
}

// groupMembers is every live process in group pgid that started no
// earlier than its leader did: the kernel keeps a group's number from
// being reused while any member lives, so with the boot matching these
// are the group the ref names, its leader gone or not.
func groupMembers(ref ProcessRef) []int {
	ents, _ := os.ReadDir("/proc")
	var out []int
	for _, e := range ents {
		pid, err := strconv.Atoi(e.Name())
		if err != nil {
			continue
		}
		st, ok := statOf(pid)
		if !ok || st.pgrp != ref.PGID || st.state == 'Z' || st.start < ref.Start {
			continue
		}
		out = append(out, pid)
	}
	return out
}

// ErrNotHere is a ref this machine's kernel cannot act on: another host,
// another boot, or a kind it does not know.
var ErrNotHere = errors.New("the process is not on this machine's kernel")

// ReapLost ends what is left of the process group ref names, after the
// dax that started it ended without closing it: SIGTERM to the group,
// then SIGKILL to what is left. It says what it found and did. A
// descendant that left the group (setsid, a job-control shell) is not
// found: it has been reparented and nothing names it.
func ReapLost(raw json.RawMessage, host string) (string, error) {
	var ref ProcessRef
	if err := json.Unmarshal(raw, &ref); err != nil {
		return "", err
	}
	if ref.Kind != "local-pgid" || ref.PGID <= 1 {
		return "", ErrNotHere
	}
	if boot, err := bootID(); err != nil || boot != ref.Boot {
		return "the machine restarted since; nothing of it is left", nil
	}
	if ref.Host != host {
		return "", ErrNotHere
	}
	left := groupMembers(ref)
	if len(left) == 0 {
		return "it had already ended", nil
	}
	_ = syscall.Kill(-ref.PGID, syscall.SIGTERM)
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) && len(groupMembers(ref)) > 0 {
		time.Sleep(50 * time.Millisecond)
	}
	if rest := groupMembers(ref); len(rest) > 0 {
		_ = syscall.Kill(-ref.PGID, syscall.SIGKILL)
	}
	return fmt.Sprintf("its process group %d (%d left running) was ended", ref.PGID, len(left)), nil
}
