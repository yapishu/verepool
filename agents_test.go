package main

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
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
	server := httptest.NewServer((&Server{store: f.s, openEnrollment: true}).handler())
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
	token := id("vp_join_") + id("")
	enrollment, err := http.NewRequestWithContext(ctx, http.MethodPost, server.URL+"/api/v1/enroll", nil)
	must(t, err)
	enrollment.Header.Set("Authorization", "Bearer "+token)
	resp, err := http.DefaultClient.Do(enrollment)
	must(t, err)
	var worker User
	must(t, json.NewDecoder(resp.Body).Decode(&worker))
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK || worker.Role != "contributor" {
		t.Fatal("self-enrollment failed")
	}
	sess := connect(token)
	defer sess.Close()
	_, verifierToken := issue("test verifier", "verifier")
	review := connect(verifierToken)
	defer review.Close()
	list, err := review.ListTools(ctx, nil)
	must(t, err)
	reviewTool := false
	for _, tool := range list.Tools {
		if tool.Name == "publish_policy" {
			t.Fatal("verifier can administer policies")
		}
		if tool.Name == "submit_review" {
			reviewTool = true
		}
	}
	if !reviewTool {
		t.Fatal("missing review tool")
	}
	var named Result
	call(sess, "set_nickname", map[string]any{"key": idKey(), "data": NicknameInput{Nickname: "Swift Fox"}}, &named)
	if named.ID != worker.ID {
		t.Fatal("renaming changed identity")
	}
	worker.Name = "Swift Fox"
	var board struct {
		Me        User
		Nicknames map[string]string
	}
	call(sess, "pool_board", map[string]any{}, &board)
	if board.Me != worker || board.Nicknames[worker.ID] != "Swift Fox" {
		t.Fatal("incorrect board identity")
	}
	hint := func(client *mcp.ClientSession, tool, id string) {
		t.Helper()
		var b State
		call(client, "pool_board", map[string]any{}, &b)
		if b.NextAction == nil || b.NextAction.Tool != tool || b.NextAction.ID != id {
			t.Fatalf("want %s %s, got %+v", tool, id, b.NextAction)
		}
	}
	hint(sess, "propose_work", "")
	var proposal, assessment, assignment Result
	call(sess, "propose_work", map[string]any{"key": idKey(), "data": map[string]string{"title": "Measure dispatch", "body": "Pair runs on matched fixtures"}}, &proposal)
	hint(review, "open_investigation", proposal.ID)
	call(review, "assess_proposal", map[string]any{"key": idKey(), "id": proposal.ID, "revision": proposal.Revision, "data": AssessmentInput{"pursue", "Small, falsifiable experiment"}}, &assessment)
	call(sess, "open_investigation", map[string]any{"key": idKey(), "id": proposal.ID, "revision": proposal.Revision, "data": Investigation{strings.Repeat("a", 40)}}, &assignment)
	hint(sess, "claim_task", assignment.ID)
	args := map[string]any{"key": idKey(), "id": assignment.ID, "data": map[string]string{}}
	var claim, retry Result
	call(sess, "claim_task", args, &claim)
	call(sess, "claim_task", args, &retry)
	if claim.Lease == "" || claim != retry {
		t.Fatal("claim retry did not return its lease")
	}
	hint(sess, "task_packet", claim.ID)
	var sideIdea Result
	call(sess, "propose_work", map[string]any{"key": idKey(), "data": map[string]string{"title": "Investigate sharing", "body": "Measure allocation on shared nouns"}}, &sideIdea)
	if sideIdea.ID == proposal.ID {
		t.Fatal("unable to record another idea during a lease")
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
	for _, check := range defaultPolicy().RequiredChecks {
		hint(review, "task_packet", claim.ID)
		r = mutate("submit_review", review, "", r.Revision, ReviewInput{Kind: "verification", Check: check, Verdict: "pass", Target: packet.Candidate.Target, Evidence: evidence.Hash, Summary: "Verified independently"})
	}
	_, machineToken := issue("machine-worker", "machine")
	machine := connect(machineToken)
	defer machine.Close()
	hint(review, "open_investigation", sideIdea.ID)
	hint(machine, "task_packet", claim.ID)
	r = mutate("submit_review", machine, "", r.Revision, ReviewInput{Kind: "machine", Verdict: "pass", Target: packet.Candidate.Target, Evidence: evidence.Hash, Summary: "Reviewed changes"})
	call(review, "task_packet", packetArgs, &packet)
	if packet.Attempt.Stage != "human" {
		t.Fatal("candidate missing from selection queue")
	}
	_, humanToken, err := f.s.addUser("selection", "reviewer")
	must(t, err)
	human := connect(humanToken)
	defer human.Close()
	mutate("submit_review", human, "", r.Revision, ReviewInput{Kind: "human", Verdict: "accept", Target: packet.Candidate.Target, Summary: "Select this patch"})
	call(sess, "report_usage", map[string]any{"key": idKey(), "data": map[string]string{"session": "fixture", "model": "provider/test-model"}}, &r)
	for _, v := range []struct {
		client        *mcp.ClientSession
		input, output int64
	}{{sess, 100, 20}, {sess, 140, 32}, {sess, 140, 32}, {review, 40, 8}} {
		call(v.client, "report_usage", map[string]any{"key": idKey(), "data": UsageReport{Session: "fixture", Input: &v.input, Output: &v.output, Model: "provider/test-model"}}, &r)
	}
	var usage UsageTally
	call(sess, "usage_totals", map[string]any{}, &usage)
	if usage.Pool != (TokenCounts{180, 40}) || usage.ByContributor[worker.ID] != (TokenCounts{140, 32}) {
		t.Fatalf("invalid usage tally %+v", usage)
	}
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

func TestPublicEnrollmentBoundaries(t *testing.T) {
	f := setup(t)
	open := (&Server{store: f.s, openEnrollment: true}).handler()
	closed := (&Server{store: f.s}).handler()
	token := id("vp_join_") + id("")
	post := func(h http.Handler, token string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(http.MethodPost, "/api/v1/enroll", nil)
		r.Header.Set("Authorization", "Bearer "+token)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w
	}
	if post(closed, token).Code != 404 || post(open, "guess").Code != 422 {
		t.Fatal("closed enrollment or token format not enforced")
	}
	var ids [2]User
	done := make(chan *httptest.ResponseRecorder, 2)
	for range ids {
		go func() { done <- post(open, token) }()
	}
	for i := range ids {
		w := <-done
		if w.Code != 200 || strings.Contains(w.Body.String(), token) {
			t.Fatal("unexpected enrollment response", w.Code)
		}
		must(t, json.Unmarshal(w.Body.Bytes(), &ids[i]))
	}
	if ids[0] != ids[1] || ids[0].Role != "contributor" {
		t.Fatal("repeated join did not reuse contributor identity")
	}
	var count int
	must(t, f.s.db.QueryRow("SELECT count(*) FROM credentials WHERE user_id=?", ids[0].ID).Scan(&count))
	if count != 1 {
		t.Fatal("duplicate credentials")
	}
	_, err := f.s.db.Exec("UPDATE credentials SET revoked=1 WHERE user_id=?", ids[0].ID)
	must(t, err)
	if post(open, token).Code != 403 {
		t.Fatal("revoked key was reactivated")
	}
	for _, tc := range []struct {
		h       http.Handler
		enabled bool
	}{{open, true}, {closed, false}} {
		w := httptest.NewRecorder()
		tc.h.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "https://pool.example/join.txt", nil))
		if strings.Contains(w.Body.String(), "https://pool.example/api/v1/enroll") != tc.enabled {
			t.Fatal("guide disagrees with enrollment setting")
		}
	}
}

func TestShellEnrollmentGuide(t *testing.T) {
	for _, tool := range []string{"sh", "curl", "python3", "mktemp", "ln"} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Skipf("%s unavailable", tool)
		}
	}
	server := httptest.NewServer((&Server{store: setup(t).s, openEnrollment: true}).handler())
	defer server.Close()
	resp, err := http.Get(server.URL + "/join.txt")
	must(t, err)
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	must(t, err)
	// Run the displayed shell blocks for enrollment, environment and HTTP board.
	var script []string
	for _, block := range strings.Split(string(body), "\n\n") {
		for _, line := range strings.Split(block, "\n") {
			if strings.HasPrefix(line, "  ") && !strings.HasPrefix(line, "  codex ") {
				script = append(script, line)
			}
		}
		if strings.Contains(block, "/api/v1/state") && strings.Contains(block, "curl -fsS") {
			break
		}
	}
	dir := t.TempDir()
	var first User
	for i := 0; i < 2; i++ {
		cmd := exec.Command("sh", "-eu", "-c", strings.Join(script, "\n"))
		cmd.Env = append(os.Environ(), "VEREPOOL_TOKEN=", "VEREPOOL_NICKNAME=Robin \"Scout\"", "XDG_CONFIG_HOME="+dir, "VEREPOOL_CREDENTIAL_FILE=")
		out, err := cmd.Output()
		must(t, err)
		d := json.NewDecoder(bytes.NewReader(out))
		var u User
		var board State
		must(t, d.Decode(&u))
		must(t, d.Decode(&board))
		if u.Name != `Robin "Scout"` || u.ID == "" || u != board.Me || u.Role != "contributor" || board.NextAction == nil || board.NextAction.Tool != "propose_work" {
			t.Fatal("shell worker did not reach the empty board")
		}
		if i == 1 && first != u {
			t.Fatal("shell worker changed identity on restart")
		}
		first = u
	}
	files, err := filepath.Glob(filepath.Join(dir, "verepool", "*", "token"))
	must(t, err)
	if len(files) != 1 {
		t.Fatal("expected one pool credential")
	}
	info, err := os.Stat(files[0])
	must(t, err)
	if info.Mode().Perm() != 0600 {
		t.Fatal("credential file must be private")
	}
}

func TestWorkHintUsesCurrentPeerAssessments(t *testing.T) {
	st := State{Me: User{ID: "worker", Role: "contributor"}, Proposals: []Proposal{{ID: "p1", Revision: 1, State: "review"}, {ID: "p2", Revision: 2, State: "review"}}, Assessments: []ProposalAssessment{
		{Proposal: "p1", Revision: 1, AssessmentInput: AssessmentInput{Recommendation: "defer"}},
		{Proposal: "p2", Revision: 1, AssessmentInput: AssessmentInput{Recommendation: "revise"}},
	}}
	if got := st.suggestWork(); got.ID != "p2" {
		t.Fatalf("unexpected proposal: %+v", got)
	}
	st.Tasks = []Task{{ID: "t", ProposalID: "p2", State: "working"}}
	if got := st.suggestWork(); got.Tool != "propose_work" {
		t.Fatalf("expected a fresh idea: %+v", got)
	}
}
