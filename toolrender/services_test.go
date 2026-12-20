package toolrender

import (
	"slices"
	"testing"

	"github.com/ChristopherDavenport/agentconsole/toolview"
	"github.com/ChristopherDavenport/agentconsole/view"
)

func ended(name, args, out string) view.Call {
	return view.Call{Name: name, Args: args, State: view.CallEnded, Output: out}
}

// services is one line a service; service_logs the name and the text; service_restart
// the state reached and the sentence.
func TestTheServiceToolsAreDrawn(t *testing.T) {
	rs := Services()
	list := ended("services", `{}`, `{"services":[{"name":"web","state":"ready","expose":[8080],"starts":1,"image":"busybox"},`+
		`{"name":"db","state":"ended","expose":[5432,5433],"starts":2,"exit_code":1,"health":"connection refused\nmore"},`+
		`{"name":"mem","state":"ended","starts":1,"out_of_memory":true}]}`)
	if got := head(rs["services"], list); got != "services" {
		t.Errorf("head %q", got)
	}
	want := []string{"web  ready  :8080  starts 1", "db  ended  :5432 :5433  starts 2  exit 1  connection refused", "mem  ended  starts 1  out of memory"}
	if got := drawn(rs["services"].Body(list, false)); !slices.Equal(got, want) {
		t.Errorf("services drawn as %q, want %q", got, want)
	}
	if l, _ := rs["services"].Body(list, false); l[0][0].Role == toolview.Error || l[1][0].Role != toolview.Error {
		t.Error("a ready service is drawn plain and one that ended as an error")
	}
	if got := drawn(rs["services"].Body(ended("services", `{}`, `{"services":[]}`), false)); !slices.Equal(got, []string{"· no services"}) {
		t.Errorf("none drawn as %q", got)
	}

	logs := ended("service_logs", `{"name":"web","tail_bytes":100}`, `{"text":"one\ntwo\nthree\n","truncated":true,"next":"c1"}`)
	if got := head(rs["service_logs"], logs); got != "service_logs web" {
		t.Errorf("logs head %q", got)
	}
	if got := drawn(rs["service_logs"].Body(logs, false)); len(got) != 2 || got[0] != "three" {
		t.Errorf("logs drawn as %q", got)
	}
	if got := drawn(rs["service_logs"].Body(logs, true)); got[0] != "· older output left out" || !slices.Equal(got[1:], []string{"one", "two", "three"}) {
		t.Errorf("logs expanded %q", got)
	}
	if got := drawn(rs["service_logs"].Body(ended("service_logs", `{"name":"web"}`, `{"text":"","truncated":false,"next":""}`), false)); !slices.Equal(got, []string{"· no output"}) {
		t.Errorf("empty logs %q", got)
	}

	restart := ended("service_restart", `{"name":"db"}`, `{"service":{"name":"db","state":"ready","starts":2},"note":"restarted empty: everything a service writes is in memory"}`)
	if got := head(rs["service_restart"], restart); got != "service_restart db" {
		t.Errorf("restart head %q", got)
	}
	if got := drawn(rs["service_restart"].Body(restart, false)); !slices.Equal(got, []string{"db  ready  starts 2", "restarted empty: everything a service writes is in memory"}) {
		t.Errorf("restart drawn as %q", got)
	}
	// A restart that is still a task, and a call that failed.
	if got := drawn(rs["service_restart"].Body(ended("service_restart", `{"name":"db"}`, "task t1 started"), false)); len(got) != 1 {
		t.Errorf("a task's sentence drawn as %q", got)
	}
	failed := view.Call{Name: "services", Args: `{}`, State: view.CallEnded, Output: `Error: no service named "x"`}
	if got := drawn(rs["services"].Body(failed, false)); len(got) != 1 {
		t.Errorf("a failure drawn as %q", got)
	}
}

// A check that had services says them in one line.
func TestACheckWithServicesSaysThem(t *testing.T) {
	r := Checks()["check"]
	c := ended("check", `{"name":"it"}`, `{"check":"it","run":1,"state":"failed","definitive":true,"services":[{"name":"web","state":"ready"},{"name":"db","state":"ended","exit_code":1}]}`)
	want := []string{"it: failed (run 1)", "services: web ready, db ended (exit 1)"}
	if got := drawn(r.Body(c, false)); !slices.Equal(got, want) {
		t.Errorf("%q, want %q", got, want)
	}
}
