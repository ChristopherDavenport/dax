package dax

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/ChristopherDavenport/dax/internal/boxconfig"
	"github.com/ChristopherDavenport/dax/internal/boxplace"
)

// A box's unit gets none of what the session holds for itself: not the
// model's key, a catalogue entry's, an MCP server's token_env or
// secret_env, nor a peer's token, whatever their names look like. This
// runs the command line down to the box server and reads a unit's secrets
// under the options it was given, so a variable the command line drops
// from them fails here.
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
			if opts, _, err := boxplace.Plan(t.Context(), *got); err != nil || opts.LooksSecret == nil || !opts.LooksSecret("a/.env") || opts.LooksSecret("a/main.go") {
				t.Errorf("the place's maker is not told what looks like a secret (%v)", err)
			}

			read := func(ref string) (string, error) {
				v, err := boxplace.UnitSecrets(context.Background(), *got, boxconfig.Settings{Unit: "u", Secrets: map[string]string{"T": ref}})
				return v["T"], err
			}
			for _, name := range tc.own {
				if v, err := read("env:" + name); err == nil || !strings.Contains(err.Error(), "which no unit is given") {
					t.Errorf("a unit's env:%s = %q, %v, want it refused", name, v, err)
				}
				if v, err := read(`command:printf '[%s]' "$` + name + `"`); err != nil || v != "[]" {
					t.Errorf("a unit's command: line reads %s as %q (%v), want nothing", name, v, err)
				}
			}
			for ref, want := range map[string]string{
				"env:PLAINVAR":                    "value-of-PLAINVAR",
				`command:printf '%s' "$PLAINVAR"`: "value-of-PLAINVAR",
			} {
				if v, err := read(ref); err != nil || v != want {
					t.Errorf("a unit's %s = %q (%v), want %q", ref, v, err, want)
				}
			}
		})
	}
}
