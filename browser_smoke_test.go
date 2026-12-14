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
	patch := "diff --git a/path/file.c b/path/file.c\n--- a/path/file.c\n+++ b/path/file.c\n@@ -1,7 +1,7 @@\n" +
		" omitted-context-marker\n context 2\n context 3\n context 4\n context 5\n context 6\n-old line\n+<sample>literal</sample>\n" +
		"diff --git a/new.c b/new.c\nnew file mode 100644\n--- /dev/null\n+++ b/new.c\n@@ -0,0 +1 @@\n+collapsed-file-marker\n"
	hash, err := f.s.upload(f.author, []byte(patch), "text/x-diff")
	must(t, err)
	f.acmd(t, f.author, "candidate", claim.ID, Patch{strings.Repeat("b", 40), hash, "Fixture patch"})
	f.acmd(t, f.verifier, "review", claim.ID, ReviewInput{Kind: "verification", Check: "correctness", Verdict: "pass", Target: f.target(t, claim.ID), Summary: "Compared **result nouns** independently.", Evidence: f.artifact(t)})
	second := cmd(t, f, f.author, "claim", f.taskReady(t), 0, map[string]any{}, "")
	f.acmd(t, f.author, "thesis", second.ID, Thesis{"second hypothesis", "source", "paired", "slower", "ownership"})
	f.acmd(t, f.author, "experiment", second.ID, Experiment{"supported", "dispatch_loop 8.2->6.1 us (-25.6%)", f.artifact(t), "host", "fixture", strings.Repeat("a", 40)})
	f.acmd(t, f.author, "candidate", second.ID, Patch{strings.Repeat("c", 40), hash, "Second patch"})
	for _, verdict := range []string{"pass", "fail"} {
		summary := "Superseded result"
		if verdict == "fail" {
			summary = "Incorrect bail on empty input."
		}
		f.acmd(t, f.verifier, "review", second.ID, ReviewInput{Kind: "verification", Check: "correctness", Verdict: verdict, Target: f.target(t, second.ID), Summary: summary, Evidence: f.artifact(t)})
	}
	_, token, err := f.s.addUser("reader", "contributor")
	must(t, err)
	handler := (&Server{store: f.s}).handler()
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		r.Header.Set("Authorization", "Bearer "+token)
		handler.ServeHTTP(w, r)
	}))
	defer s.Close()
	guest := httptest.NewServer(handler)
	defer guest.Close()
	page, err := f.s.research(t.Context(), 0, 0, "fixture hypothesis", "")
	must(t, err)
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	for _, tc := range []struct {
		url  string
		want []string
	}{
		{s.URL + "/#research/" + strconv.FormatInt(page.Results[0].ID, 10), []string{"<h2>Correctness argument</h2>", "<td>Fixture</td>", `<td class="align-right">8 ms</td>`, "&lt;aside&gt;Literal markup&lt;/aside&gt;"}},
		{s.URL + "/#policy", []string{"<h3>Write for the next Vere maintainer</h3>", "<dd>4 hours</dd>", "24 hours from claim", "Urbit benchmark desk</a>"}},
		{s.URL + "/tasks/" + task, []string{"Copy agent instruction", `record="` + task + `"`, "<h2>Correctness argument</h2>", "path/file.c", "new.c", "2 files", "4 unchanged lines", "+&lt;sample&gt;literal&lt;/sample&gt;", "Download patch"}},
		{guest.URL + "/#board", []string{"Measure dispatch", "Sign in", "Overview"}},
		{guest.URL + "/#research", []string{"fixture hypothesis", "Correctness argument"}},
		{guest.URL + "/#task/" + task, []string{"Independent reviews", "<strong>result nouns</strong>", "Sign in to inspect the patch", "Correctness argument"}},
		{guest.URL + "/#reviews", []string{"Passed checks", "Failed checks", "Incorrect bail on empty input.", "correctness · pass"}},
		{guest.URL + "/#reviews/notes", []string{"<strong>result nouns</strong>", "Incorrect bail on empty input.", "Contributor benchmarks"}},
		{guest.URL + "/#reviews/passed", []string{"<strong>result nouns</strong>", "Pending · performance · resources · machine review", "<td>Fixture</td>", `<td class="align-right">8 ms</td>`}},
		{guest.URL + "/#reviews/failed", []string{"Incorrect bail on empty input.", "<td>dispatch_loop</td><td>8.2 us</td><td>6.1 us</td><td>-25.6%</td>"}},
		{s.URL + "/#reviews/passed", []string{"Download evidence", "correctness · pass", "<strong>result nouns</strong>"}},
		{guest.URL + "/#people", []string{"Contributors", "Accepted patches"}},
	} {
		cmd := exec.CommandContext(ctx, chrome, "--headless", "--disable-gpu", "--disable-dev-shm-usage", "--no-first-run", "--user-data-dir="+t.TempDir(), "--virtual-time-budget=3000", "--dump-dom", tc.url)
		html, err := cmd.Output()
		must(t, err)
		if strings.HasPrefix(tc.url, guest.URL) {
			for _, private := range []string{"Edit my nickname", "Create agent credential", "New proposal", "Upload evidence", "Download evidence", "Download patch", "Sign out"} {
				if strings.Contains(string(html), private) {
					t.Fatalf("%s shows %q to guests", tc.url, private)
				}
			}
		}
		if strings.Contains(tc.url, "#reviews") && strings.Contains(string(html), "Superseded result") {
			t.Fatal("reviews list includes a superseded verdict")
		}
		if strings.HasSuffix(tc.url, "/passed") && strings.Contains(string(html), "Incorrect bail") ||
			strings.HasSuffix(tc.url, "/failed") && strings.Contains(string(html), "result nouns") {
			t.Fatal("reviews filter includes a different verdict")
		}
		if strings.Contains(string(html), "omitted-context-marker") || strings.Contains(string(html), "collapsed-file-marker") {
			t.Fatal("initial preview includes folded context or file body")
		}
		for _, wanted := range tc.want {
			if !strings.Contains(string(html), wanted) {
				t.Fatalf("%s missing rendered %s", tc.url, wanted)
			}
		}
	}
}
