package dax

// This file is `execute`: the extensions' tools served over MCP on
// standard input and output, or over HTTP with --listen, run inside the
// sandbox where they are to act, for a session elsewhere to drive.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/signal"
	"regexp"
	"slices"
	"strings"
	"time"

	workspace "github.com/ChristopherDavenport/agentworkspace"
	sdk "github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/spf13/cobra"

	"github.com/ChristopherDavenport/workspace-mcp/offer"
	wsplace "github.com/ChristopherDavenport/workspace-mcp/place"
	"github.com/ChristopherDavenport/workspace-mcp/toolset"

	"github.com/ChristopherDavenport/dax/agent"
	"github.com/ChristopherDavenport/dax/extension"
	"github.com/ChristopherDavenport/dax/tool"
)

// imageDigest is an image's digest as a container workspace's ref
// names it (agentworkspace RFC 0001 §12).
var imageDigest = regexp.MustCompile(`^sha256:[0-9a-f]{64}$`)

// executeKinds are the workspace kinds --kind takes.
var executeKinds = []string{workspace.KindLocal, workspace.KindContainer, workspace.KindRemote}

// executeFlags are dax execute's.
type executeFlags struct {
	root, passEnv, kind, ref, host, project, instance, listen string
	placeJSON                                                 string
	maxRead                                                   int64
	insecure, observe                                         bool
}

func (f *executeFlags) defs() []flagDef {
	return []flagDef{
		flagOf(&f.root, "root", "", "directory the tools act in; default the current directory"),
		flagOf(&f.maxRead, "max-read-bytes", 0, fmt.Sprintf("the most a session's max_read_bytes may be (the most bytes of a file the read tool scans, edit rewrites and the bash analyzer reads): a session gets its own setting up to this, and a dax older than the setting gets this; 0 is dax's default, %d", tool.DefaultMaxRead)),
		flagOf(&f.passEnv, "pass-env", "", "comma-separated variables that look like credentials to pass to the tools' processes anyway"),
		flagOf(&f.kind, "kind", workspace.KindRemote, "the workspace's kind as the session records it: "+strings.Join(executeKinds, ", ")),
		flagOf(&f.ref, "ref", "", "the workspace's ref as the session records it: with --kind container the digest of the image the container runs (sha256:<64 hex>, docker inspect -f '{{.Image}}' <container>), required; otherwise the host's name, its default"),
		flagOf(&f.host, "host", "", "the machine the workspace is on, as the session records it (workspace.host); default none"),
		flagOf(&f.project, "project", "", "the project's identity, for dax sessions list, memory and the session's header, when --ref is not it: a box's name beside the image digest --ref names; default the ref"),
		flagOf(&f.instance, "instance", "", "the file system's instance as the session records it (workspace.instance): a container's ID, set when a restart gives a new file system; default none"),
		flagOf(&f.listen, "listen", "", "serve over HTTP at this address (127.0.0.1:7777) instead of on standard input and output; a loopback address unless --insecure-no-auth"),
		flagOf(&f.insecure, "insecure-no-auth", false, "with --listen, take an address that is not loopback: nothing authenticates a client, so anyone who can reach it can run commands here"),
		flagOf(&f.placeJSON, "place-json", "", "the made part of the place statement, as JSON (agentworkspace's Place with only made members and items): the box host's word on what the place is, served as workspace:///place; checked, and a refused one exits 2; default none"),
		flagOf(&f.observe, "observe", false, "serve the place's observed members too: the ecosystems the project declares and the toolchains on the place's path, found in the workspace"),
	}
}

var executeRelations = relations{goesWith: []rule{{"insecure-no-auth", "listen", ""}}}

// newExecuteCmd is dax execute (runExecute).
func newExecuteCmd(p program) *cobra.Command {
	f := &executeFlags{}
	cmd := &cobra.Command{
		Use:    "execute",
		Short:  "serve the tools over MCP, on stdio or with --listen over HTTP",
		Hidden: true,
		Long: "Serves the tools over MCP on standard input and output, or over HTTP with --listen, " +
			"for a session started with its executor here; reads no config file.\n\n" +
			"Kept for `executor` configs until `workspace-mcp serve` has HTTP.",
		Args:    argsAtMost(0),
		PreRunE: executeRelations.preRun,
		RunE:    func(cmd *cobra.Command, _ []string) error { return runExecute(cmd.Context(), f, p) },
		// A box's dax runs it with the words the box host's dax gives.
		Annotations: map[string]string{olderCaller: "an --executor command line takes --flags now, and a box host that sends -flags is an older dax: start the session with this one, whose box host makes the box again with it"},
	}
	defineFlags(cmd.Flags(), f.defs())
	return cmd
}

// runExecute serves the tools of every extension that has Tools,
// dax-coding and the program's less those it left out, over MCP on
// standard input and output, until the client hangs up or a signal
// comes. The pipe is the credential: whoever started the process (a
// docker exec, an ssh, a kubectl exec) is the client, so there is no
// listener and no token.
//
// With --listen it serves over MCP's streamable HTTP transport instead,
// each client a session of its own over the same workspace, until a
// signal comes. Nothing authenticates a client yet, so the address
// must be a loopback one, reached from elsewhere through a tunnel,
// unless --insecure-no-auth says to serve whoever reaches it.
//
// No config file is read. The sandbox controls the files a config would
// be read from, and the policy is the controlling session's, so the
// flags are all there is. The workspace's processes inherit this
// process's environment with credentials removed, as a session's do;
// the model's key is never here to remove.
//
// Standard output carries MCP and nothing else: for as long as the
// server runs, os.Stdout is standard error, so a stray print cannot
// corrupt the stream, and the tools' processes get no standard input
// and have their output captured.
func runExecute(ctx context.Context, f *executeFlags, p program) error {
	if !slices.Contains(executeKinds, f.kind) {
		return fmt.Errorf("execute: --kind %q: want one of %s", f.kind, strings.Join(executeKinds, ", "))
	}
	if f.kind == workspace.KindContainer && !imageDigest.MatchString(f.ref) {
		// agentworkspace RFC 0001 §12: a container's ref is its image's
		// digest, and the instance and the machine are never in it.
		got := "none"
		if f.ref != "" {
			got = fmt.Sprintf("%q", f.ref)
		}
		return fmt.Errorf("execute: --kind container needs --ref, the digest of the image the container runs (sha256:<64 hex>, from docker inspect -f '{{.Image}}' <container>), not %s: pass the container's ID as --instance, and a name that outlives it as --project", got)
	}
	if f.maxRead < 0 {
		return errors.New("execute: --max-read-bytes: want a positive number of bytes")
	}
	made, err := executePlace(f.placeJSON)
	if err != nil {
		return &statusError{status: 2, err: err}
	}
	pass, err := splitPassEnv("execute", f.passEnv)
	if err != nil {
		return err
	}
	dir := f.root
	if dir == "" {
		wd, err := os.Getwd()
		if err != nil {
			return err
		}
		dir = wd
	}
	descRef := f.ref
	if descRef == "" {
		if h, err := os.Hostname(); err == nil {
			descRef = h
		}
	}

	var ln net.Listener
	if f.listen != "" {
		var err error
		if ln, err = executeListen(f.listen, f.insecure); err != nil {
			return err
		}
		defer ln.Close()
	}

	// Each session's tools are built for it, at the read limit it asks
	// for up to --max-read-bytes: dax-coding's, and the ToolEnv's.
	exts := p.servedExtensions
	ws, err := workspace.NewLocal(dir, tool.DefaultEnv(pass))
	if err != nil {
		return fmt.Errorf("workspace: %w", err)
	}
	defer ws.Close()
	ctx, stop := signal.NotifyContext(ctx, stopSignals...)
	defer stop()
	// The extensions' tools are the sets the server serves, its sessions'
	// files one lock; the processes are served with them.
	sets, err := agent.ServedSets(exts, tool.NewFiles(ws))
	if err != nil {
		return err
	}
	// The processes started for the session end at a signal before
	// the session's close waits for the requests reading them.
	srv, err := offer.NewServer(offer.ServeOptions{
		Name: p.name, Version: p.version,
		Descriptor:   workspace.Descriptor{Kind: f.kind, Ref: descRef, Host: f.host, Instance: f.instance, Root: ws.Root()},
		Project:      f.project,
		Done:         ctx.Done(),
		MaxReadBytes: f.maxRead,
		Processes:    true,
		Place:        made,
		Observe:      f.observe,
	}, toolset.Env{Workspace: ws}, sets...)
	if err != nil {
		return err
	}
	defer srv.Close()
	if ln != nil {
		return serveExecute(ctx, ln, srv, ws.Root(), f.insecure)
	}

	mcpOut := os.Stdout
	os.Stdout = os.Stderr
	defer func() { os.Stdout = mcpOut }()
	err = srv.Run(ctx, &sdk.IOTransport{Reader: os.Stdin, Writer: nopCloser{mcpOut}})
	if ctx.Err() != nil {
		// A signal, or the caller's end: the client is gone or going.
		return nil
	}
	return err
}

// executePlace is --place-json's made part of the place statement: decoded,
// validated and checked by workspace-mcp's place.CheckMade, so a statement
// that names an observed or declared member is refused as the box host's
// word. The empty string is none.
func executePlace(data string) (*workspace.Place, error) {
	if data == "" {
		return nil, nil
	}
	var made workspace.Place
	if err := json.Unmarshal([]byte(data), &made); err != nil {
		return nil, fmt.Errorf("execute: --place-json: %w", err)
	}
	if err := made.Validate(); err != nil {
		return nil, fmt.Errorf("execute: --place-json: %w", err)
	}
	if err := wsplace.CheckMade(made); err != nil {
		return nil, fmt.Errorf("execute: --place-json: %w", err)
	}
	return &made, nil
}

// splitPassEnv is a --pass-env list, the variables separated by commas,
// for mode's errors.
func splitPassEnv(mode, list string) ([]string, error) {
	var pass []string
	for v := range strings.SplitSeq(list, ",") {
		if v = strings.TrimSpace(v); v == "" {
			continue
		}
		if strings.ContainsAny(v, "= \t") {
			return nil, fmt.Errorf("%s: --pass-env: %q is not a variable name", mode, v)
		}
		pass = append(pass, v)
	}
	return pass, nil
}

// executeListen listens on addr for `execute --listen`: a loopback
// address, or with insecure any. Nothing authenticates a client yet,
// so whoever reaches the address runs the tools.
func executeListen(addr string, insecure bool) (net.Listener, error) {
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		return nil, fmt.Errorf("execute: --listen %q: %w", addr, err)
	}
	if port == "" || port == "0" {
		port = "7777"
	}
	refuse := fmt.Errorf("execute: --listen %q: nothing authenticates a client yet, so dax execute listens on loopback only (127.0.0.1, ::1 or localhost); from another machine, tunnel to it: ssh -L %s:127.0.0.1:%s <this host>; --insecure-no-auth serves anyone who can reach the address", addr, port, port)
	if !insecure && !isLoopbackHost(host) {
		return nil, refuse
	}
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		return nil, fmt.Errorf("execute: --listen: %w", err)
	}
	if a, ok := ln.Addr().(*net.TCPAddr); !insecure && (!ok || !a.IP.IsLoopback()) {
		ln.Close()
		return nil, refuse
	}
	return ln, nil
}

// serveExecute serves srv over HTTP on ln until ctx ends, and says on
// standard error where, which the user connects --executor to. srv's
// processes end with ctx (ServeOptions.Done) before the server shuts
// down.
func serveExecute(ctx context.Context, ln net.Listener, srv *offer.Server, root string, insecure bool) error {
	hs := &http.Server{Handler: offer.Handler(srv, ctx.Done()), ReadHeaderTimeout: 10 * time.Second, IdleTimeout: serveIdle}
	served := make(chan error, 1)
	go func() { served <- hs.Serve(ln) }()
	url := "http://" + servedHost(ln.Addr())
	fmt.Fprintf(os.Stderr, "dax execute: serving %s at %s\n", root, url)
	if a, ok := ln.Addr().(*net.TCPAddr); insecure && (!ok || !a.IP.IsLoopback()) {
		fmt.Fprintf(os.Stderr, "dax execute: warning: no authentication: anyone who can reach %s can run commands in %s\n", url, root)
	}
	var err error
	select {
	case <-ctx.Done():
	case err = <-served:
	}
	sctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	hs.Shutdown(sctx)
	hs.Close()
	if err != nil && !errors.Is(err, http.ErrServerClosed) {
		return fmt.Errorf("execute: %w", err)
	}
	return nil
}

// nopCloser is standard output as the transport's writer: closing the
// transport leaves it open, as the SDK's stdio transport does.
type nopCloser struct{ io.Writer }

func (nopCloser) Close() error { return nil }

// servedExtensions are the extensions whose tools `dax execute` and `dax
// workspace-mcp` serve, at
// the read limit maxRead: the program's selection with its tool-less ones
// left out. The box's place serves the same sets (openBox in place.go).
func (p program) servedExtensions(maxRead int64) ([]extension.Extension, error) {
	exts, err := p.selected(choice{MaxReadBytes: maxRead})
	if err != nil {
		return nil, err
	}
	return slices.DeleteFunc(exts, func(e extension.Extension) bool { return e.Tools == nil }), nil
}
