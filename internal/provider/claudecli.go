package provider

// The claude-cli provider: the user's installed claude CLI as the
// model, through github.com/ChristopherDavenport/claude-cli-openresponses-provider. Everything
// dax knows of that provider is in this file, bar its name in a switch
// in provider.go and in internal/config.

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"

	claudecli "github.com/ChristopherDavenport/claude-cli-openresponses-provider"
	"github.com/ChristopherDavenport/dax/internal/modelinfo"
	"github.com/ChristopherDavenport/openresponses"
)

// claudecliCheck refuses the settings the provider has no use for: it
// takes no key and no URL, since the CLI signs in and makes the
// requests itself.
func claudecliCheck(spec Spec) error {
	if spec.KeyEnv != "" || len(spec.KeyCommand) > 0 || spec.KeyLogin != "" {
		return errors.New("claude-cli: it takes no key; the claude CLI signs in itself")
	}
	if spec.BaseURL != "" || spec.SessionHeader != "" || spec.ClientHeader != "" {
		return errors.New("claude-cli: base_url, session_header and client_header are not supported; the claude CLI makes the requests")
	}
	return nil
}

// claudecliModel makes the CLI m's streamer, and says in the banner
// which login the CLI is on. Its state is kept under
// ~/.dax/claude-cli, and dax's own keys are kept out of the CLI's
// environment; what the CLI signs in with is left alone.
func claudecliModel(ctx context.Context, m *Model, spec Spec) error {
	home, err := os.UserHomeDir()
	if err != nil {
		return fmt.Errorf("claude-cli: %w", err)
	}
	dir := filepath.Join(home, ".dax", "claude-cli")
	cc, err := claudecli.New(claudecli.Options{Dir: dir, Scrub: spec.KeyScrub, Logf: fileLog(filepath.Join(dir, "claude-cli.log"))})
	if err != nil {
		return err
	}
	m.Endpoint = "the installed claude CLI"
	// How the CLI says it is signed in, which costs no request. dax
	// cannot sign it in: that is the user's to do, with the CLI. A CLI
	// that cannot be asked (not installed, too old) is left for the
	// first request to report.
	if login, err := cc.Login(ctx); err == nil {
		if !login.SignedIn {
			_ = cc.Close()
			return errors.New("claude-cli: Claude Code is not signed in; run `claude auth login`, then start dax again")
		}
		m.Endpoint += ", " + login.String()
	}
	m.Streamer = cc
	m.Close = cc.Close
	m.Describer = claudecliDescriber{cc}
	return nil
}

// fileLog appends what the claude-cli provider reports to a file: it
// has no other place to say that a CLI session was started, restarted
// or resumed, since the front owns the screen.
func fileLog(path string) func(string, ...any) {
	return func(format string, args ...any) {
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			return
		}
		f, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
		if err != nil {
			return
		}
		defer f.Close()
		fmt.Fprintf(f, "%s "+format+"\n", append([]any{time.Now().Format(time.RFC3339)}, args...)...)
	}
}

// claudecliDescriber says what the claude CLI knows of a model: the
// context window it serves it at, which sizes dax's compaction now
// that the CLI's own is off, and the efforts it takes. The CLI is
// asked, by a process that makes no request of the model, once for a
// model and a CLI version. A CLI that cannot be asked (not installed,
// too old to answer) leaves the model at assumedWindow, the smallest
// window a current Claude model has, and says the window is assumed.
// Every model it serves takes images: Claude models all do, and the
// provider sends a message's and a tool result's inline images to the
// CLI as image blocks.
type claudecliDescriber struct{ m *claudecli.Model }

const assumedWindow = 200_000

func (d claudecliDescriber) Describe(ctx context.Context, model string) (modelinfo.Info, error) {
	info := modelinfo.Info{Model: model, Source: "claude-cli", ContextWindow: assumedWindow, WindowFrom: "claude-cli default", Reasons: modelinfo.Yes, Images: modelinfo.Yes}
	got, err := d.m.Describe(ctx, model)
	if err != nil {
		if known, ok := d.m.Info(model); ok && known.ContextWindow > 0 {
			info.ContextWindow, info.MaxOutput, info.WindowFrom = known.ContextWindow, known.MaxOutputTokens, ""
		}
		return info, nil
	}
	info.ContextWindow, info.MaxOutput, info.WindowFrom = got.ContextWindow, got.MaxOutputTokens, ""
	if got.Listed {
		// The CLI's own list. A model whose thinking cannot be turned
		// off has no none, so "think off" is fitted to its lowest
		// effort and dax says so.
		info.Efforts = []openresponses.ReasoningEffort{}
		if got.ThinkingOff {
			info.Efforts = append(info.Efforts, openresponses.ReasoningEffortNone)
		}
		for _, e := range got.Efforts {
			switch e {
			case "low":
				info.Efforts = append(info.Efforts, openresponses.ReasoningEffortLow)
			case "medium":
				info.Efforts = append(info.Efforts, openresponses.ReasoningEffortMedium)
			case "high":
				info.Efforts = append(info.Efforts, openresponses.ReasoningEffortHigh)
			case "xhigh":
				info.Efforts = append(info.Efforts, openresponses.ReasoningEffortXHigh)
			}
		}
	}
	return info, nil
}
