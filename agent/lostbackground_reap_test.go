//go:build linux

package agent

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/ChristopherDavenport/agentsession"
	"github.com/ChristopherDavenport/agenttool"

	"github.com/ChristopherDavenport/dax/internal/taskref"
	"github.com/ChristopherDavenport/dax/tool"
)

// groupOf is every live process in group pgid, with its command name.
func groupOf(pgid int) map[int]string {
	out := map[int]string{}
	ents, _ := os.ReadDir("/proc")
	for _, e := range ents {
		pid, err := strconv.Atoi(e.Name())
		if err != nil {
			continue
		}
		b, err := os.ReadFile("/proc/" + e.Name() + "/stat")
		if err != nil {
			continue
		}
		open, end := bytes.IndexByte(b, '('), bytes.LastIndexByte(b, ')')
		if open < 0 || end < 0 {
			continue
		}
		f := strings.Fields(string(b[end+1:]))
		if len(f) < 3 || f[0] == "Z" {
			continue
		}
		if g, _ := strconv.Atoi(f[2]); g == pgid {
			out[pid] = string(b[open+1 : end])
		}
	}
	return out
}

// reapChildEnv names, in a child test process, the directories the
// first dax's session uses: Dir, Root and UserDir, joined by newlines.
const reapChildEnv = "DAX_R12_REAP_CHILD"

// Round 12 (Q4): a background process outlives a dax that dies without
// closing its tools; the started record's ref lets the resumed session
// find its process group and end it, grandchildren included, and the
// ended record says so. The first dax is this test binary run again as a
// child, killed with SIGKILL once its process runs: nothing of its own
// ends the process, and its session lock goes with it.
func TestAResumeReapsTheProcessGroupItsRecordNames(t *testing.T) {
	ctx := context.Background()
	o := options(t, &scripted{calls: [][2]string{{"background", `{"action":"start","command":"bash -c 'sleep 60; echo done'"}`}}})
	if dirs := os.Getenv(reapChildEnv); dirs != "" {
		f := strings.Split(dirs, "\n")
		o.Dir, o.Root, o.UserDir = f[0], f[1], f[2]
		s, err := New(ctx, o)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := promptOn(ctx, s, "start it", nil); err != nil {
			t.Fatal(err)
		}
		pgid := 0
		for _, e := range sessionEntries(t, s) {
			if c, ok := e.(*agentsession.CustomEntry); ok && c.NS == agenttool.BackgroundNS {
				var rec taskref.Record
				var ref tool.ProcessRef
				if json.Unmarshal(c.Data, &rec) == nil && json.Unmarshal(rec.Ref, &ref) == nil {
					pgid = ref.PGID
				}
			}
		}
		fmt.Println("READY", s.ID(), pgid)
		select {}
	}

	cmd := exec.Command(os.Args[0], "-test.run=^TestAResumeReapsTheProcessGroupItsRecordNames$", "-test.count=1")
	cmd.Env = append(os.Environ(), reapChildEnv+"="+o.Dir+"\n"+o.Root+"\n"+o.UserDir)
	out, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	cmd.Stderr = os.Stderr
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer cmd.Process.Kill()
	var id string
	var pgid int
	sc := bufio.NewScanner(out)
	for sc.Scan() {
		if rest, ok := strings.CutPrefix(sc.Text(), "READY "); ok {
			id, rest, _ = strings.Cut(rest, " ")
			pgid, _ = strconv.Atoi(rest)
			break
		}
		t.Logf("child: %s", sc.Text())
	}
	if id == "" {
		t.Fatal("the child dax never started its process")
	}
	if err := cmd.Process.Signal(syscall.SIGKILL); err != nil {
		t.Fatal(err)
	}
	_ = cmd.Wait()
	t.Logf("the first dax (pid %d) was killed", cmd.Process.Pid)
	var before map[int]string
	for range 100 {
		if before = groupOf(pgid); hasSleep(before) {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Logf("group %d after the kill, before the resume: %v", pgid, before)
	if !hasSleep(before) {
		t.Fatalf("no sleep left in group %d to reap: %v", pgid, before)
	}

	r, err := Resume(ctx, o, id)
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	var ref tool.ProcessRef
	for _, e := range sessionEntries(t, r) {
		c, ok := e.(*agentsession.CustomEntry)
		if !ok || c.NS != agenttool.BackgroundNS {
			continue
		}
		var rec taskref.Record
		if err := json.Unmarshal(c.Data, &rec); err != nil {
			t.Fatal(err)
		}
		t.Logf("record: %s", c.Data)
		if rec.Phase == agenttool.BackgroundStarted {
			if err := json.Unmarshal(rec.Ref, &ref); err != nil {
				t.Fatalf("started record's ref: %v", err)
			}
		}
	}
	if ref.Kind != "local-pgid" || ref.PGID <= 1 {
		t.Fatalf("ref = %+v", ref)
	}
	after := groupOf(ref.PGID)
	t.Logf("group %d after the resume: %v", ref.PGID, after)
	if len(after) != 0 {
		t.Errorf("left running after the resume: %v", after)
		_ = syscall.Kill(-ref.PGID, syscall.SIGKILL)
	}
	recs, _ := backgroundEntries(t, r)
	var reason string
	for _, bg := range recs {
		if bg.Phase == agenttool.BackgroundEnded && strings.HasPrefix(bg.Reason, lostReason) {
			reason = bg.Reason
		}
	}
	if !strings.Contains(reason, "; reaped: ") {
		t.Errorf("ended reason = %q, want it to say reaped", reason)
	}
}

func hasSleep(g map[int]string) bool {
	for _, name := range g {
		if name == "sleep" {
			return true
		}
	}
	return false
}
