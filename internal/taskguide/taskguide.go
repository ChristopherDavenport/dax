// Package taskguide holds what dax tells the model about work that runs
// as a task (agenttool RFC 0002, What the model is told): the guidance a
// call that hands back a task gives as its immediate result, and the
// names and descriptions of the task tools (ext/tasks). Every producer
// of tasks in dax uses these words, so they are changed in one place.
//
// The wording was tried against a real model: without "arrives by
// itself" and "do not poll", models polled, slept, or waited for a task
// they had no need to wait for.
//
// Experimental: it follows agenttool RFC 0002 and changes with it.
package taskguide

import "fmt"

// The task tools' names.
const (
	ListTool   = "tasks"
	OutputTool = "task_output"
	WaitTool   = "task_wait"
	CancelTool = "task_cancel"
)

// Started is the guidance for work running as the task id, for a call's
// immediate result. what names the work in a few words, capitalised, as
// the start of a sentence: "Background process [3]", "The explore
// sub-agent".
func Started(what, id string) string {
	return fmt.Sprintf("%s is running as task %s. "+
		"Its result comes to you by itself as a message when it ends; do not poll it, sleep, or call anything to wait for it. "+
		"Go on with other work, or end your turn if nothing else needs doing. "+
		"Only to look at it early, to wait when your very next step needs it, or to stop it: %s, %s, %s.",
		what, id, OutputTool, WaitTool, CancelTool)
}

// shared ends every task tool's description.
const shared = " Results of tasks arrive by themselves as messages when they end, whatever you do; " +
	"use this only to look early, to wait when your next step needs the end, or to stop one. Never call it in a loop."

// The task tools' descriptions.
const (
	ListDesc   = "List the tasks your calls started (background processes, background sub-agents, any tool's long work): id, tool, state, how long." + shared
	OutputDesc = "Read a task's new output since your last read of it (or its status message when it keeps no output), " +
		"optionally waiting up to wait_seconds for it to end first." + shared
	WaitDesc = "Wait for a task to end, at most seconds (default 60, at most 120), then say its state. " +
		"Its result is not returned here: it arrives as a message right after." + shared
	CancelDesc = "Stop a task. Its end is delivered as cancelled." + shared
)
