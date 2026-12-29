package dax

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ChristopherDavenport/agentsession"
	"github.com/ChristopherDavenport/agentsession/cas"
	"github.com/ChristopherDavenport/openresponses"
)

// The config's compact is the session's budget, --compact goes over it, and the
// record says which it was.
func TestCompactOfTheConfig(t *testing.T) {
	t.Parallel()
	srv := httptest.NewServer(http.StripPrefix("/v1", openresponses.NewHandler(&flow{})))
	t.Cleanup(srv.Close)
	config := filepath.Join(t.TempDir(), "config.json")
	write(t, config, `{"compact":20000}`)
	for _, tc := range []struct {
		name string
		args []string
		want []string
	}{
		{"the config's", nil, []string{`"compact_budget":20000`, `"budget_from":"config"`}},
		{"the flag's", []string{"--compact", "30000"}, []string{`"compact_budget":30000`, `"budget_from":"flag"`}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			sessions := filepath.Join(t.TempDir(), "sessions")
			runDax(t, t.TempDir(), "", append([]string{"--config", config, "--sessions", sessions, "--provider", "openresponses",
				"--base-url", srv.URL + "/v1", "--model", "m", "-p", "hi"}, tc.args...)...)
			store, err := cas.Open(sessions)
			must(t, err)
			defer store.Close()
			for found, err := range store.List(t.Context(), agentsession.ListFilter{}) {
				must(t, err)
				data, err := json.Marshal(found.Header)
				must(t, err)
				for _, want := range tc.want {
					if !strings.Contains(string(data), want) {
						t.Errorf("the header lacks %s: %s", want, data)
					}
				}
				return
			}
			t.Error("no session is recorded")
		})
	}
}
