package main

import (
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestLocalUsageReporter(t *testing.T) {
	if _, err := exec.LookPath("python3"); err != nil {
		t.Skip("python3 unavailable")
	}
	f := setup(t)
	_, token, err := f.s.addUser("metered", "contributor")
	must(t, err)
	handler := (&Server{store: f.s}).handler()
	var requests []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/v1/commands" {
			b, err := io.ReadAll(r.Body)
			if err != nil {
				t.Error(err)
				return
			}
			requests = append(requests, string(b))
			r.Body = io.NopCloser(strings.NewReader(string(b)))
		}
		handler.ServeHTTP(w, r)
	}))
	defer server.Close()
	res, err := http.Get(server.URL + "/static/report-usage.py")
	must(t, err)
	body, err := io.ReadAll(res.Body)
	must(t, err)
	res.Body.Close()
	dir := t.TempDir()
	script := filepath.Join(dir, "report-usage.py")
	must(t, os.WriteFile(script, body, 0600))
	thread := "aaaaaaaa-aaaa-aaaa-aaaa-aaaaaaaaaaaa"
	sessions := filepath.Join(dir, "sessions", "2026", "12", "01")
	must(t, os.MkdirAll(sessions, 0700))
	rollout := filepath.Join(sessions, "rollout-start-"+thread+".jsonl")
	must(t, os.WriteFile(rollout, []byte(strings.Join([]string{
		`{"type":"session_meta","payload":{"id":"` + thread + `"}}`,
		`{"type":"turn_context","payload":{"model":"first"}}`,
		`{"type":"response_item","payload":{"private":"private-prompt"}}`,
		`{"type":"event_msg","payload":{"type":"token_count","info":{"total_token_usage":{"input_tokens":85,"cached_input_tokens":10,"output_tokens":20,"reasoning_output_tokens":4}}}}`,
		`{"type":"turn_context","payload":{"model":"second"}}`,
		`{"type":"event_msg","payload":{"type":"token_count","info":{"total_token_usage":{"input_tokens":100,"output_tokens":30}}}}`,
		`{"type":"event_msg","payload":{"type":"token_count","info":null}}`,
		`{"part`,
	}, "\n")), 0600))
	run := func(mode, stdin string, good bool) {
		t.Helper()
		c := exec.Command("python3", script, mode, "--pool", server.URL)
		c.Env = append(os.Environ(), "VEREPOOL_TOKEN="+token, "CODEX_HOME="+dir, "CODEX_THREAD_ID="+thread)
		c.Stdin = strings.NewReader(stdin)
		output, err := c.CombinedOutput()
		if (err == nil) != good {
			t.Fatalf("%s: %v: %s", mode, err, output)
		}
	}
	claude := `{"type":"assistant","message":{"content":"private-prompt","usage":{"output_tokens":1}}}
{"type":"result","session_id":"private-session","modelUsage":{"claude":{"inputTokens":3,"cacheReadInputTokens":12,"cacheCreationInputTokens":5,"outputTokens":4}}}
{"type":"result","session_id":"private-session","modelUsage":{"claude":{"inputTokens":5,"cacheReadInputTokens":14,"cacheCreationInputTokens":5,"outputTokens":7}}}
`
	run("claude", `{"type":"assistant","message":{"content":"private-prompt"}}`, false)
	for i := 0; i < 2; i++ {
		run("codex", "", true)
		run("claude", claude, true)
	}
	m := emptyMetrics()
	must(t, f.s.readMetrics(t.Context(), "", "", "", map[string]*poolMetrics{"": &m}))
	if m.Input != 124 || m.Output != 37 || m.ByModel["first"].Input != 85 || m.ByModel["second"].Output != 10 || m.ByModel["claude"].Reports != 2 {
		t.Fatal(jsonText(m))
	}
	for _, body := range requests {
		if strings.Contains(body, "private-") || strings.Contains(body, thread) || strings.Contains(body, token) {
			t.Fatal("raw session data appeared in request")
		}
	}
}

func TestUsageCheckpoint(t *testing.T) {
	f := setup(t)
	checkOverview := func(want string) {
		t.Helper()
		w := httptest.NewRecorder()
		(&Server{store: f.s}).handler().ServeHTTP(w, httptest.NewRequest("GET", "/overview", nil))
		if w.Code != 200 || !strings.Contains(w.Body.String(), want) {
			t.Fatalf("missing overview label %q", want)
		}
	}
	r := cmd(t, f, f.author, "report_usage", "", 0, map[string]any{"session": "test", "model": "model"}, "")
	if r.UsageCheckpoint == "" || !strings.Contains(r.Message, "no token counters") {
		t.Fatal("model-only receipt")
	}
	checkOverview("No measured token counts")
	claim := cmd(t, f, f.author, "claim", f.taskReady(t), 0, map[string]any{}, "")
	r = cmd(t, f, f.author, "heartbeat", claim.ID, claim.Revision, map[string]any{}, claim.Lease)
	if !strings.Contains(r.UsageCheckpoint, "/join.txt") {
		t.Fatal("lease lacks metering instructions")
	}
	r = cmd(t, f, f.author, "report_usage", "", 0, map[string]any{"session": "test", "input_tokens": 0, "output_tokens": 0}, "")
	if r.UsageCheckpoint != "" || !strings.Contains(r.Message, "0 input and 0 output") {
		t.Fatal("measured receipt")
	}
	checkOverview("0 input · 0 output")
}
