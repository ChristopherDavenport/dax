// Package tool holds dax-coding's tools, which are workspace-mcp's
// standard tools: read, write, edit, glob, grep, ls, bash and
// background, the git reads a front shows, and the analysis their
// facts claims make. Each name here is an alias, a constant, a variable
// or a function that forwards to github.com/ChristopherDavenport/workspace-mcp/tools,
// so the tools and their checks are the library's, and a program that
// uses workspace-mcp's tools directly gets the same behaviour. The names
// are the ones dax's public API had before the switch.
//
// Any extension uses this package for its own tools: Files to turn a
// path the model gives into the workspace's and confine it (ReadFile,
// WriteFile, Update, Stat, ReadDir), DefaultEnv for the environment of
// a local workspace's processes, and BashSubjects, PathSubjects and
// Analyzer to read a command line or a path as the policy does. The
// file tools act through a workspace.Workspace, never os or os/exec.
package tool

import (
	"context"
	"encoding/json"

	"github.com/ChristopherDavenport/agentpolicy"
	"github.com/ChristopherDavenport/agenttool"
	"github.com/ChristopherDavenport/workspace-mcp/tools"

	workspace "github.com/ChristopherDavenport/agentworkspace"
)

// Constants.
const (
	// DefaultMaxRead is the most bytes of one file read scans, and the
	// largest file edit will rewrite.
	DefaultMaxRead = tools.DefaultMaxRead
	// MaxImageBytes is the largest image read returns as one.
	MaxImageBytes = tools.MaxImageBytes
	// NoticeTail is the most of a process's unread output an ExitNotice
	// carries.
	NoticeTail = tools.NoticeTail
	// RefPrefix starts the subject of a reading tool's path that is in
	// one of the workspace's read roots.
	RefPrefix = tools.RefPrefix
	// StampField is the name of the field a harness sets on a call the
	// policy allowed without asking. Calls carry it as "stamp".
	StampField = tools.StampField
	// LinksUnknown is the subject a call is decided as when the
	// workspace cannot say where a path's links lead.
	LinksUnknown = tools.LinksUnknown
)

// Variables.
var (
	// ErrGone is ReadCheckout's error for a directory that no longer
	// exists.
	ErrGone = tools.ErrGone
	// ErrLinksUnknown is Resolve's error where the workspace cannot say
	// where a link leads.
	ErrLinksUnknown = tools.ErrLinksUnknown
	// ErrNoGit is ReadCheckout's error for a workspace with no git to run.
	ErrNoGit = tools.ErrNoGit
	// ErrOutside is what a path that leaves the workspace gets.
	ErrOutside = tools.ErrOutside
)

// Types. Their methods are the library's.
type (
	// Analyzer decides which command lines run without asking.
	Analyzer = tools.Analyzer
	// Check is the verdict on a command line.
	Check = tools.Check
	// StageCheck is the verdict on one stage of a command line.
	StageCheck = tools.StageCheck
	// Files is the file tools' view of a workspace.Workspace.
	Files = tools.Files
	// Git is what a front shows of the workspace's repository.
	Git = tools.Git
	// GitChange is the workspace's change against a commit.
	GitChange = tools.GitChange
	// GitCheckout is a git checkout's state.
	GitCheckout = tools.GitCheckout
	// ExitNotice is what the background tool says of a process that
	// ended on its own.
	ExitNotice = tools.ExitNotice
	// ProcessInfo is one background process as a ProcessList gives it.
	ProcessInfo = tools.ProcessInfo
	// ProcessList reads the processes a background tool holds.
	ProcessList = tools.ProcessList

	// BashArgs are the arguments of the bash tool.
	BashArgs = tools.BashArgs
	// EditArgs are the arguments of the edit tool.
	EditArgs = tools.EditArgs
	// GlobArgs are the arguments of the glob tool.
	GlobArgs = tools.GlobArgs
	// GrepArgs are the arguments of the grep tool.
	GrepArgs = tools.GrepArgs
	// LSArgs are the arguments of the ls tool.
	LSArgs = tools.LSArgs
	// ProcessArgs are the background tool's arguments.
	ProcessArgs = tools.ProcessArgs
	// ReadArgs are the arguments of the read tool.
	ReadArgs = tools.ReadArgs
	// WriteArgs are the arguments of the write tool.
	WriteArgs = tools.WriteArgs
	// ReadOutputArgs are read_output's arguments.
	ReadOutputArgs = tools.ReadOutputArgs

	// BashOption configures the bash tool.
	BashOption = tools.BashOption
	// ProcessOption configures the background tool.
	ProcessOption = tools.ProcessOption
	// ReadOption configures the read tool.
	ReadOption = tools.ReadOption
)

// NewFiles is the tools' view of ws. The workspace stays its owner's to
// close.
func NewFiles(ws workspace.Workspace) *Files { return tools.NewFiles(ws) }

// Bash returns a tool that runs a shell command at the workspace's root.
func Bash(f *Files, opts ...BashOption) agenttool.Tool { return tools.Bash(f, opts...) }

// BashSubjects returns the subjects splitter of the bash tool for the
// workspace f.
func BashSubjects(f *Files, maxFile int64) agentpolicy.Subjects {
	return tools.BashSubjects(f, maxFile)
}

// Builtins returns read, write, edit, glob, grep, ls and bash.
func Builtins(f *Files, maxRead int64, bash ...BashOption) []agenttool.Tool {
	return tools.Builtins(f, maxRead, bash...)
}

// BuiltinsWith is Builtins with options for the background tool.
func BuiltinsWith(f *Files, maxRead int64, process []ProcessOption, bash ...BashOption) []agenttool.Tool {
	return tools.BuiltinsWith(f, maxRead, process, bash...)
}

// ChildEnv is base without its credentials, except those in pass.
func ChildEnv(base, pass []string, secrets ...string) []string {
	return tools.ChildEnv(base, pass, secrets...)
}

// ConfinableBash reports whether a bash call may be taken as confined.
// protected names path components a confined call may not name beside
// the library's own; dax passes ".dax", its project directory.
func ConfinableBash(args json.RawMessage, f agenttool.Facts, protected ...string) bool {
	return tools.ConfinableBash(args, f, protected...)
}

// ConfinablePath reports whether a file tool's call may be taken as
// confined. protected names path components beside the library's own;
// dax passes ".dax", its project directory.
func ConfinablePath(f agenttool.Facts, protected ...string) bool {
	return tools.ConfinablePath(f, protected...)
}

// DefaultEnv is the current environment through ChildEnv.
func DefaultEnv(pass []string, secrets ...string) []string {
	return tools.DefaultEnv(pass, secrets...)
}

// Edit returns a tool that replaces one exact occurrence of a string.
func Edit(ws *Files, opts ...ReadOption) agenttool.Tool { return tools.Edit(ws, opts...) }

// GitDiff reads the change of the workspace's root against base, or
// against HEAD when base is empty.
func GitDiff(ctx context.Context, f *Files, base string, max int64) (GitChange, error) {
	return tools.GitDiff(ctx, f, base, max)
}

// GitDiffIn is GitDiff of the directory dir, a name relative to the
// workspace's root.
func GitDiffIn(ctx context.Context, f *Files, dir, base string, max int64) (GitChange, error) {
	return tools.GitDiffIn(ctx, f, dir, base, max)
}

// GitHead reads the branch and whether the tree is dirty, for a status
// line.
func GitHead(ctx context.Context, f *Files) (Git, error) { return tools.GitHead(ctx, f) }

// GitMoves reads a bash command line for the git commands in it that
// can move a checkout, and says where.
func GitMoves(cmd string, f *Files) (dirs []string, all bool) { return tools.GitMoves(cmd, f) }

// Glob returns a tool that lists files whose path matches a pattern.
func Glob(ws *Files) agenttool.Tool { return tools.Glob(ws) }

// Grep returns a tool that searches files for a regular expression.
func Grep(ws *Files) agenttool.Tool { return tools.Grep(ws) }

// ImageType is the media type of an image file named name, or "".
func ImageType(name string, data []byte) string { return tools.ImageType(name, data) }

// ImageURL is data as a data URL of media type mt.
func ImageURL(mt string, data []byte) string { return tools.ImageURL(mt, data) }

// LS returns a tool that lists directories.
func LS(ws *Files) agenttool.Tool { return tools.LS(ws) }

// PathCalls is what a read of name, a path as a file tool takes it,
// would touch.
func PathCalls(f *Files, name string) ([]agenttool.FactCall, error) {
	return tools.PathCalls(f, name)
}

// PathSubjects returns the subjects splitter of a file tool.
func PathSubjects(f *Files, field, def string) agentpolicy.Subjects {
	return tools.PathSubjects(f, field, def)
}

// Process returns the background tool over f's workspace.
func Process(f *Files, maxFile int64, opts ...ProcessOption) agenttool.Tool {
	return tools.Process(f, maxFile, opts...)
}

// Read returns a tool that reads a file with line numbers.
func Read(ws *Files, opts ...ReadOption) agenttool.Tool { return tools.Read(ws, opts...) }

// ReadOnly returns the tools that only look: read, glob, grep and ls.
func ReadOnly(f *Files, maxRead int64) []agenttool.Tool { return tools.ReadOnly(f, maxRead) }

// ReadOutput returns read_output.
func ReadOutput() agenttool.Tool { return tools.ReadOutput() }

// ReadCheckout reads the state of the git checkout holding dir.
func ReadCheckout(ctx context.Context, f *Files, dir string) (GitCheckout, error) {
	return tools.ReadCheckout(ctx, f, dir)
}

// ReadableBash reports whether a bash call's facts are the analyzer's
// full reading of its line.
func ReadableBash(f agenttool.Facts) bool { return tools.ReadableBash(f) }

// StampArgs is the policy's side of an auto-allowed bash call.
func StampArgs(ctx context.Context, an *Analyzer, args json.RawMessage) (out json.RawMessage, changed bool, err error) {
	return tools.StampArgs(ctx, an, args)
}

// Text returns the text a tool produced, for tests and renderers.
func Text(r agenttool.Result) string { return tools.Text(r) }

// Write returns a tool that creates or replaces a file.
func Write(ws *Files) agenttool.Tool { return tools.Write(ws) }

// WithExitNotice calls fn once for each process that ends on its own.
func WithExitNotice(fn func(ExitNotice)) ProcessOption { return tools.WithExitNotice(fn) }

// WithList attaches l to the background tool, so l reads the processes
// it holds.
func WithList(l *ProcessList) ProcessOption { return tools.WithList(l) }

// WithMaxFile sets the largest file the auto-allowed cat, head, tail,
// wc and grep may be given.
func WithMaxFile(n int64) BashOption { return tools.WithMaxFile(n) }

// WithMaxRead sets the most bytes one read call scans.
func WithMaxRead(n int64) ReadOption { return tools.WithMaxRead(n) }

// WithOneShot says that the processes a call starts end when the call
// returns.
func WithOneShot() BashOption { return tools.WithOneShot() }

// WithOwner has the background tool ask fn, of each start call's
// context, whose the process is.
func WithOwner(fn func(context.Context) string) ProcessOption { return tools.WithOwner(fn) }

// WithoutTaskOutput says the background tool's tasks keep no output.
func WithoutTaskOutput() ProcessOption { return tools.WithoutTaskOutput() }

// WithoutTasks says the background tool's calls make no tasks.
func WithoutTasks() ProcessOption { return tools.WithoutTasks() }
