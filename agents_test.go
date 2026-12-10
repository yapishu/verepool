package main

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

type testBearer string

func (b testBearer) RoundTrip(req *http.Request) (*http.Response, error) {
	r := req.Clone(req.Context())
	r.Header.Set("Authorization", "Bearer "+string(b))
	return http.DefaultTransport.RoundTrip(r)
}

func TestAgentHandoff(t *testing.T) {
	f := setup(t)
	task := f.taskReady(t)
	server := httptest.NewServer((&Server{store: f.s}).handler())
	defer server.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
	defer cancel()
	issue := func(name, role string) (User, string) {
		t.Helper()
		_, curator, err := f.s.addUser(name+"-curator", "admin")
		must(t, err)
		request, err := http.NewRequestWithContext(ctx, "POST", server.URL+"/api/v1/agents", strings.NewReader(jsonText(map[string]string{"name": name, "role": role})))
		must(t, err)
		request.AddCookie(&http.Cookie{Name: "vere_session", Value: curator})
		request.Header.Set("Origin", server.URL)
		response, err := http.DefaultClient.Do(request)
		must(t, err)
		defer response.Body.Close()
		if response.StatusCode != 201 {
			t.Fatalf("issue credential: %s", response.Status)
		}
		var body struct {
			Identity User
			Token    string
		}
		must(t, json.NewDecoder(response.Body).Decode(&body))
		return body.Identity, body.Token
	}
	connect := func(token string) *mcp.ClientSession {
		t.Helper()
		client := mcp.NewClient(&mcp.Implementation{Name: "worker", Version: "1"}, nil)
		sess, err := client.Connect(ctx, &mcp.StreamableClientTransport{Endpoint: server.URL + "/mcp", HTTPClient: &http.Client{Transport: testBearer(token)}, DisableStandaloneSSE: true, MaxRetries: -1}, nil)
		must(t, err)
		return sess
	}
	call := func(sess *mcp.ClientSession, tool string, args any, dest any) {
		t.Helper()
		result, err := sess.CallTool(ctx, &mcp.CallToolParams{Name: tool, Arguments: args})
		must(t, err)
		if len(result.Content) != 1 {
			t.Fatalf("%s content: %v", tool, result.Content)
		}
		content := result.Content[0].(*mcp.TextContent).Text
		if result.IsError {
			t.Fatalf("%s: %s", tool, content)
		}
		must(t, json.Unmarshal([]byte(content), dest))
	}
	for _, path := range []string{"/join.txt", "/agent-api.md"} {
		response, err := http.Get(server.URL + path)
		must(t, err)
		b, err := io.ReadAll(response.Body)
		response.Body.Close()
		must(t, err)
		if response.StatusCode != 200 || !strings.Contains(string(b), "/mcp") {
			t.Errorf("missing public instructions at %s", path)
		}
	}
	worker, token := issue("test bench agent", "contributor")
	sess := connect(token)
	defer sess.Close()
	_, verifierToken := issue("test verifier", "verifier")
	review := connect(verifierToken)
	defer review.Close()
	list, err := review.ListTools(ctx, nil)
	must(t, err)
	reviewTool := false
	for _, tool := range list.Tools {
		if tool.Name == "claim_task" {
			t.Fatal("verifier can claim")
		}
		if tool.Name == "submit_review" {
			reviewTool = true
		}
	}
	if !reviewTool {
		t.Fatal("missing review tool")
	}
	var board struct{ Me User }
	call(sess, "pool_board", map[string]any{}, &board)
	if board.Me != worker {
		t.Fatal("incorrect board identity")
	}
	args := map[string]any{"key": idKey(), "id": task, "data": map[string]string{}}
	var claim, retry Result
	call(sess, "claim_task", args, &claim)
	call(sess, "claim_task", args, &retry)
	if claim.Lease == "" || claim != retry {
		t.Fatal("claim retry did not return its lease")
	}
	packetArgs := map[string]string{"attempt": claim.ID}
	var packet struct {
		Attempt   Attempt
		Candidate Candidate
	}
	call(review, "task_packet", packetArgs, &packet)
	if packet.Attempt.Owner != worker.ID || packet.Attempt.LeaseToken != "" {
		t.Fatal("invalid verifier packet")
	}
	mutate := func(tool string, session *mcp.ClientSession, actorLease string, rev int, data any) Result {
		t.Helper()
		var out Result
		call(session, tool, map[string]any{"id": claim.ID, "revision": rev, "lease": actorLease, "key": idKey(), "data": data}, &out)
		return out
	}
	r := mutate("publish_thesis", sess, claim.Lease, claim.Revision, Thesis{"dispatch", "paper", "paired runs", "slower", "memory"})
	var evidence struct{ Hash string }
	call(sess, "upload_evidence", map[string]string{"text": "fixture samples"}, &evidence)
	if evidence.Hash != digest([]byte("fixture samples")) {
		t.Fatal("evidence hash mismatch")
	}
	r = mutate("record_experiment", sess, claim.Lease, r.Revision, Experiment{"supported", "test fixture", evidence.Hash, "host", "fixture", strings.Repeat("a", 40)})
	var archive researchPage
	call(sess, "search_research", map[string]string{"outcome": "supported"}, &archive)
	if len(archive.Results) != 1 || archive.Results[0].Attempt != claim.ID {
		t.Fatal("experiment missing")
	}
	r = mutate("submit_candidate", sess, claim.Lease, r.Revision, Patch{strings.Repeat("b", 40), evidence.Hash, "fixture patch"})
	call(review, "task_packet", packetArgs, &packet)
	if packet.Candidate.Target == "" {
		t.Fatal("missing sealed target")
	}
	call(review, "upload_evidence", map[string]string{"text": "fixture verification"}, &evidence)
	mutate("submit_review", review, "", r.Revision, map[string]string{"kind": "verification", "check": defaultPolicy().RequiredChecks[0], "verdict": "pass", "target": packet.Candidate.Target, "evidence": evidence.Hash, "summary": "verified fixture"})
	_, err = f.s.db.Exec("UPDATE credentials SET revoked=1 WHERE user_id=?", worker.ID)
	must(t, err)
	if _, err = sess.ListTools(ctx, nil); err == nil {
		t.Fatal("revoked credential retained access")
	}
}

func TestJoinGuideUsesRequestOrigin(t *testing.T) {
	handler := (&Server{store: setup(t).s}).handler()
	for _, tc := range []struct {
		url, forwardedProto, origin string
	}{
		{"http://127.0.0.1:8080/join.txt", "", "http://127.0.0.1:8080"},
		{"https://[::1]:8443/join.txt", "", "https://[::1]:8443"},
		{"http://pool.example/join.txt", "https", "https://pool.example"},
	} {
		t.Run(tc.origin, func(t *testing.T) {
			req := httptest.NewRequest("GET", tc.url, nil)
			req.Header.Set("X-Forwarded-Proto", tc.forwardedProto)
			w := httptest.NewRecorder()
			handler.ServeHTTP(w, req)
			body := w.Body.String()
			if w.Code != 200 || strings.Contains(body, "$POOL_URL") {
				t.Fatalf("guide status %d or unresolved URL", w.Code)
			}
			for _, path := range []string{"/#agents", "/mcp", "/agent-api.md", "/api/v1/state"} {
				if !strings.Contains(body, tc.origin+path) {
					t.Errorf("missing %s%s", tc.origin, path)
				}
			}
		})
	}
}
