package provider

import (
	"context"
	"errors"
	"slices"
	"testing"

	"github.com/ChristopherDavenport/dax/internal/modelinfo"
	"github.com/ChristopherDavenport/openresponses"
)

// fakeStreamer records which connection a request reached.
type fakeStreamer struct {
	name string
	got  *[]string
}

func (f fakeStreamer) CreateStream(_ context.Context, req openresponses.Request, _ openresponses.EventSink) error {
	*f.got = append(*f.got, f.name+":"+req.Model)
	return nil
}

type fakeDescriber struct{ window int64 }

func (d fakeDescriber) Describe(_ context.Context, model string) (modelinfo.Info, error) {
	return modelinfo.Info{Model: model, ContextWindow: d.window, Images: modelinfo.Yes}, nil
}

// fakeBuild builds a fake model per spec's base URL, failing the first
// failFirst builds of any spec, and counts builds and closes.
type fakeBuild struct {
	got       []string
	builds    map[string]int
	closed    []string
	failFirst int
}

func (b *fakeBuild) build(_ context.Context, spec Spec) (Model, error) {
	b.builds[spec.BaseURL]++
	if b.builds[spec.BaseURL] <= b.failFirst {
		return Model{}, errors.New("cannot build")
	}
	name := spec.BaseURL
	return Model{
		Streamer:         fakeStreamer{name, &b.got},
		SubagentStreamer: fakeStreamer{name + "/sub", &b.got},
		Describer:        fakeDescriber{window: 1000},
		Close:            func() error { b.closed = append(b.closed, name); return nil },
	}, nil
}

func newTestRouter(b *fakeBuild) *Router {
	main := Model{Streamer: fakeStreamer{"main", &b.got}, Close: func() error { b.closed = append(b.closed, "main"); return nil }}
	return NewRouter(main, []Route{
		{Spec: Spec{BaseURL: "a"}, Models: []string{"a1", "a2"}},
		{Spec: Spec{BaseURL: "b"}, Models: []string{"b1"}},
	}, b.build, nil)
}

func TestTheRouterSendsEachRequestToItsModelsConnection(t *testing.T) {
	ctx := context.Background()
	for _, tc := range []struct {
		name   string
		sub    bool
		models []string
		want   []string
	}{
		{"by id", false, []string{"a1", "b1", "a2"}, []string{"a:a1", "b:b1", "a:a2"}},
		{"an id no route names goes to main", false, []string{"main-model", "other"}, []string{"main:main-model", "main:other"}},
		{"sub-agents take a connection's own streamer", true, []string{"a1", "main-model"}, []string{"a/sub:a1", "main:main-model"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			b := &fakeBuild{builds: map[string]int{}}
			r := newTestRouter(b)
			s := r.Streamer()
			if tc.sub {
				s = r.SubagentStreamer()
			}
			for _, m := range tc.models {
				if err := s.CreateStream(ctx, openresponses.Request{Model: m}, nil); err != nil {
					t.Fatal(err)
				}
			}
			if !slices.Equal(b.got, tc.want) {
				t.Fatalf("got %v, want %v", b.got, tc.want)
			}
		})
	}
}

func TestTheRouterBuildsAConnectionOnceOnFirstUseAndRetriesAFailure(t *testing.T) {
	ctx := context.Background()
	b := &fakeBuild{builds: map[string]int{}, failFirst: 1}
	r := newTestRouter(b)
	if len(b.builds) != 0 {
		t.Fatalf("built before any request: %v", b.builds)
	}
	s := r.Streamer()
	if err := s.CreateStream(ctx, openresponses.Request{Model: "a1"}, nil); err == nil {
		t.Fatal("a failed build was not the request's error")
	}
	for _, m := range []string{"a1", "a2", "a1"} {
		if err := s.CreateStream(ctx, openresponses.Request{Model: m}, nil); err != nil {
			t.Fatal(err)
		}
	}
	if b.builds["a"] != 2 || b.builds["b"] != 0 {
		t.Fatalf("builds = %v, want a twice (one failure, one success) and b never", b.builds)
	}
	// Each connection fits by its own describer.
	if w, _ := r.Describe(ctx, "a1"); w.ContextWindow != 1000 {
		t.Fatalf("a1's window = %d, want its connection's 1000", w.ContextWindow)
	}
	if !r.TakesImages(ctx, "a1") || r.TakesImages(ctx, "main-model") {
		t.Fatal("TakesImages did not ask the model's own connection")
	}
	if err := r.Close(); err != nil {
		t.Fatal(err)
	}
	if want := []string{"main", "a"}; !slices.Equal(b.closed, want) {
		t.Fatalf("closed %v, want %v (b was never built)", b.closed, want)
	}
	if err := s.CreateStream(ctx, openresponses.Request{Model: "b1"}, nil); err == nil || b.builds["b"] != 0 {
		t.Fatal("a connection was built after Close")
	}
}

func TestScrubForKeepsAConnectionsOwnKeyAndClaudeCLIsSignIn(t *testing.T) {
	all := []string{"OPENROUTER_API_KEY", "ANTHROPIC_API_KEY", "MY_KEY", "MCP_TOKEN", "CLAUDE_CODE_OAUTH_TOKEN"}
	for _, tc := range []struct {
		name string
		spec Spec
		want []string
	}{
		{"openrouter keeps its own", Spec{Provider: "openrouter"}, []string{"ANTHROPIC_API_KEY", "MY_KEY", "MCP_TOKEN", "CLAUDE_CODE_OAUTH_TOKEN"}},
		{"api_key_env is its own", Spec{Provider: "openresponses", KeyEnv: "MY_KEY"}, []string{"OPENROUTER_API_KEY", "ANTHROPIC_API_KEY", "MCP_TOKEN", "CLAUDE_CODE_OAUTH_TOKEN"}},
		{"a key command owns no variable", Spec{Provider: "anthropic", KeyCommand: []string{"key"}}, all},
		{"claude-cli keeps its sign-in", Spec{Provider: "claude-cli"}, []string{"OPENROUTER_API_KEY", "MY_KEY", "MCP_TOKEN"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := ScrubFor(tc.spec, all); !slices.Equal(got, tc.want) {
				t.Fatalf("got %v, want %v", got, tc.want)
			}
		})
	}
}

// compactingStreamer is a fakeStreamer with a compaction endpoint.
type compactingStreamer struct{ fakeStreamer }

func (compactingStreamer) Compact(context.Context, openresponses.CompactRequest) (*openresponses.CompactResponse, error) {
	return &openresponses.CompactResponse{}, nil
}

func TestTheRouterRoutesEveryEntryAndSendsARawIDToTheLiveConnection(t *testing.T) {
	ctx := context.Background()
	for _, tc := range []struct {
		name   string
		use    string // the model Use is given first, "" for none
		models []string
		want   []string
	}{
		{"the main connection's entries are routed", "", []string{"m1", "raw"}, []string{"main:m1", "main:raw"}},
		{"a raw id follows the entry Use chose", "a1", []string{"raw", "m1", "b1"}, []string{"a:raw", "main:m1", "b:b1"}},
		{"Use of a raw id keeps the live connection", "raw", []string{"other"}, []string{"main:other"}},
		{"Use of the main connection's entry takes it back", "m1", []string{"raw"}, []string{"main:raw"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			b := &fakeBuild{builds: map[string]int{}}
			main := Model{Streamer: fakeStreamer{"main", &b.got}}
			r := NewRouter(main, []Route{
				{Models: []string{"m1"}, Main: true},
				{Spec: Spec{BaseURL: "a"}, Models: []string{"a1"}},
				{Spec: Spec{BaseURL: "b"}, Models: []string{"b1"}},
			}, b.build, nil)
			if tc.use != "" {
				if err := r.Use(ctx, tc.use); err != nil {
					t.Fatal(err)
				}
			}
			for _, m := range tc.models {
				if err := r.Streamer().CreateStream(ctx, openresponses.Request{Model: m}, nil); err != nil {
					t.Fatal(err)
				}
			}
			if !slices.Equal(b.got, tc.want) {
				t.Fatalf("got %v, want %v", b.got, tc.want)
			}
		})
	}
}

func TestUseBuildsTheConnectionNowAndAFailureChangesNothing(t *testing.T) {
	ctx := context.Background()
	b := &fakeBuild{builds: map[string]int{}, failFirst: 1}
	r := newTestRouter(b)
	if err := r.Use(ctx, "a1"); err == nil {
		t.Fatal("a failed build was not Use's error")
	}
	if b.builds["a"] != 1 {
		t.Fatalf("builds = %v, want a built once by Use", b.builds)
	}
	if err := r.Streamer().CreateStream(ctx, openresponses.Request{Model: "raw"}, nil); err != nil {
		t.Fatal(err)
	}
	if want := []string{"main:raw"}; !slices.Equal(b.got, want) {
		t.Fatalf("after a failed Use got %v, want %v: the live connection changed", b.got, want)
	}
	if err := r.Use(ctx, "a1"); err != nil || b.builds["a"] != 2 {
		t.Fatalf("Use again = %v, builds %v; want the build retried", err, b.builds)
	}
}

func TestCompactsAsksTheModelsOwnConnection(t *testing.T) {
	ctx := context.Background()
	var got []string
	main := Model{Streamer: compactingStreamer{fakeStreamer{"main", &got}}}
	b := &fakeBuild{builds: map[string]int{}}
	r := NewRouter(main, []Route{{Spec: Spec{BaseURL: "a"}, Models: []string{"a1"}}}, b.build, nil)
	for _, tc := range []struct {
		model string
		want  bool
	}{{"main-model", true}, {"a1", false}} {
		ok, err := r.Compacts(ctx, tc.model)
		if err != nil || ok != tc.want {
			t.Errorf("Compacts(%s) = %v, %v; want %v", tc.model, ok, err, tc.want)
		}
	}
	// Compacts leaves the live connection alone: a raw id stays on main.
	if ok, _ := r.Compacts(ctx, "raw"); !ok {
		t.Error("Compacts moved the live connection")
	}
}
