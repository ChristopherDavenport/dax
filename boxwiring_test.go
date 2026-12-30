package dax

import (
	"context"
	"errors"
	"slices"
	"testing"

	"github.com/ChristopherDavenport/dax/internal/boxplace"
)

// A box's unit gets none of what the session holds for itself: not the
// model's key, a catalogue entry's, an MCP server's token_env or
// secret_env, nor a peer's token, whatever their names look like. This
// runs the command line down to the box server and looks at the options it
// was given, so a variable the command line drops from them fails here.
func TestABoxUnitGetsNoneOfDaxsOwnKeys(t *testing.T) {
	const servers = `"mcp_servers":{
			"lin":{"command":"lin-mcp","in":"host","secret_env":["SERVERVAR"]},
			"u":{"url":"https://mcp.example/","token_env":"BEARERVAR"}},
		"remote_agents":{"reviewer":{"url":"https://reviewer.example","token_env":"PEERVAR"}}`
	for _, tc := range []struct {
		name  string
		model string // the config's members that choose the model
		own   []string
	}{
		{
			name:  "one model",
			model: `"provider":"openresponses","base_url":"http://127.0.0.1:1","model":"m","api_key_env":"MODELVAR"`,
			own:   []string{"MODELVAR", "SERVERVAR", "BEARERVAR", "PEERVAR"},
		},
		{
			name: "a catalogue",
			model: `"models":{
				"first":{"provider":"openresponses","base_url":"http://127.0.0.1:1","model":"m","api_key_env":"MODELVAR","use":"most work"},
				"second":{"provider":"openresponses","base_url":"http://127.0.0.1:2","model":"n","api_key_env":"SECONDVAR","use":"hard work"}},
				"model":"first"`,
			own: []string{"MODELVAR", "SECONDVAR", "SERVERVAR", "BEARERVAR", "PEERVAR"},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := home(t)
			t.Chdir(t.TempDir())
			// Names no rule takes for a key, so only the command line's
			// own list keeps them out.
			for _, v := range append([]string{"PLAINVAR"}, tc.own...) {
				t.Setenv(v, "value-of-"+v)
			}
			cfg := h + "/config.json"
			write(t, cfg, `{"box":{},`+tc.model+`,`+servers+`}`)

			stop := errors.New("stop at the box server")
			var got *boxplace.Options
			p := program{name: "dax", version: "test", boxServer: func(_ context.Context, o boxplace.Options, _ boxplace.ServerSettings) (*boxplace.Server, error) {
				got = &o
				return nil, stop
			}}
			if err := run(context.Background(), sessionArgs([]string{"--config", cfg}), p); !errors.Is(err, stop) || got == nil {
				t.Fatalf("run = %v, want it to reach the box server", err)
			}
			if got.LooksSecret == nil || !got.LooksSecret("a/.env") || got.LooksSecret("a/main.go") {
				t.Error("the place's maker is not told what looks like a secret")
			}

			// What a unit reads of them is package boxplace's own tests.
			if got.Environ != nil {
				t.Errorf("a unit's secrets are resolved in %q, want this process's environment", got.Environ)
			}
			for _, name := range tc.own {
				if !slices.Contains(got.Never, name) {
					t.Errorf("%s is not kept from every unit: %q", name, got.Never)
				}
			}
			if slices.Contains(got.Never, "PLAINVAR") {
				t.Errorf("a variable that is none of dax's is kept from every unit: %q", got.Never)
			}
		})
	}
}
