package main

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"testing"
	"time"
)

// Exercise client rendering with the same embedded files and CSP as the running pool.
func TestResearchBrowser(t *testing.T) {
	chrome := os.Getenv("VEREPOOL_TEST_CHROME")
	if chrome == "" {
		t.Skip("set VEREPOOL_TEST_CHROME to run the browser test")
	}
	f := setup(t)
	task := f.taskReady(t)
	claim := cmd(t, f, f.author, "claim", task, 0, map[string]any{}, "")
	f.acmd(t, f.author, "thesis", claim.ID, Thesis{"fixture hypothesis", "source", "paired", "slower", "ownership"})
	summary := "## Correctness argument\n\nCompared final nouns.\n\n| Workload | Baseline | Candidate |\n| --- | ---: | ---: |\n| Fixture | 10 ms | 8 ms |\n\n<aside>Literal markup</aside>"
	f.acmd(t, f.author, "experiment", claim.ID, Experiment{"supported", summary, f.artifact(t), "host", "fixture", strings.Repeat("a", 40)})
	_, token, err := f.s.addUser("reader", "contributor")
	must(t, err)
	handler := (&Server{store: f.s}).handler()
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		r.Header.Set("Authorization", "Bearer "+token)
		handler.ServeHTTP(w, r)
	}))
	defer s.Close()
	page, err := f.s.research(t.Context(), 0, 0, "", "")
	must(t, err)
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	for _, tc := range []struct {
		path string
		want []string
	}{
		{"/#research/" + strconv.FormatInt(page.Results[0].ID, 10), []string{"<h2>Correctness argument</h2>", "<td>Fixture</td>", `<td class="align-right">8 ms</td>`, "&lt;aside&gt;Literal markup&lt;/aside&gt;"}},
		{"/tasks/" + task, []string{"Copy agent instruction", `record="` + task + `"`, "<h2>Correctness argument</h2>"}},
	} {
		cmd := exec.CommandContext(ctx, chrome, "--headless", "--disable-gpu", "--disable-dev-shm-usage", "--no-first-run", "--user-data-dir="+t.TempDir(), "--virtual-time-budget=3000", "--dump-dom", s.URL+tc.path)
		html, err := cmd.Output()
		must(t, err)
		for _, wanted := range tc.want {
			if !strings.Contains(string(html), wanted) {
				t.Fatalf("%s missing rendered %s", tc.path, wanted)
			}
		}
	}
}
