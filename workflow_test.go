package main

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

type fixture struct {
	s                                                 *Store
	admin, author, other, verifier, machine, reviewer User
	now                                               time.Time
	task                                              string
}

func setup(t *testing.T) *fixture {
	t.Helper()
	s, err := openStore(filepath.Join(t.TempDir(), "test.db"))
	must(t, err)
	t.Cleanup(func() { s.db.Close() })
	must(t, s.init())
	f := &fixture{s: s, now: time.Date(2026, 12, 2, 12, 0, 0, 0, time.UTC)}
	s.now = func() time.Time { return f.now }
	for role, dest := range map[string]*User{"admin": &f.admin, "contributor": &f.author, "reviewer": &f.reviewer, "verifier": &f.verifier, "machine": &f.machine} {
		u, _, e := s.addUser(role, role)
		must(t, e)
		*dest = u
	}
	f.other, _, err = s.addUser("other", "contributor")
	must(t, err)
	return f
}
func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}
func cmd(t *testing.T, f *fixture, u User, op, id string, rev int, data any, lease string) Result {
	t.Helper()
	r, err := f.s.command(context.Background(), u, idKey(), Command{op, id, rev, lease, json.RawMessage(jsonText(data))})
	must(t, err)
	return r
}
func idKey() string { return id("test_") }
func (f *fixture) taskReady(t *testing.T) string {
	t.Helper()
	p := cmd(t, f, f.author, "propose", "", 0, map[string]string{"title": "Investigate dispatch", "body": "A falsifiable idea with a bounded scope."}, "")
	cmd(t, f, f.admin, "proposal_decide", p.ID, 1, map[string]string{"decision": "ready", "reason": "Worth measuring"}, "")
	r := cmd(t, f, f.admin, "task", "", 0, map[string]any{"proposal": p.ID, "title": "Measure dispatch", "body": "Preserve Nock semantics and inspect resource costs.", "baseline": strings.Repeat("a", 40)}, "")
	f.task = r.ID
	return r.ID
}
func (f *fixture) attempt(t *testing.T, id string) Attempt {
	t.Helper()
	state, err := f.s.snapshot(f.author)
	must(t, err)
	for _, a := range state.Attempts {
		if a.ID == id {
			return a
		}
	}
	t.Fatal("attempt missing")
	return Attempt{}
}
func (f *fixture) acmd(t *testing.T, u User, op, id string, d any) Result {
	t.Helper()
	a := f.attempt(t, id)
	return cmd(t, f, u, op, id, a.Revision, d, a.LeaseToken)
}
func (f *fixture) artifact(t *testing.T) string {
	t.Helper()
	h, err := f.s.upload(f.author, []byte("test fixture raw evidence; not a real benchmark result"), "text/plain")
	must(t, err)
	return h
}
func (f *fixture) candidate(t *testing.T) string {
	t.Helper()
	r := cmd(t, f, f.author, "claim", f.taskReady(t), 0, map[string]any{}, "")
	f.acmd(t, f.author, "thesis", r.ID, Thesis{"reduce dispatch work", "paper section 2", "paired test", "no useful effect", "sharing and error traces"})
	f.acmd(t, f.author, "experiment", r.ID, Experiment{"supported", "Fixture only", f.artifact(t), "test hardware", "fixture 1", strings.Repeat("a", 40)})
	f.acmd(t, f.author, "candidate", r.ID, Patch{strings.Repeat("b", 40), f.artifact(t), "Fixture patch"})
	return r.ID
}
func (f *fixture) target(t *testing.T, aID string) string {
	state, err := f.s.snapshot(f.author)
	must(t, err)
	a := f.attempt(t, aID)
	for _, c := range state.Candidates {
		if c.ID == a.CandidateID {
			return c.Target
		}
	}
	t.Fatal("candidate missing")
	return ""
}
func (f *fixture) pass(t *testing.T, aID string) {
	target := f.target(t, aID)
	for _, check := range defaultPolicy().RequiredChecks {
		f.acmd(t, f.verifier, "review", aID, ReviewInput{Target: target, Kind: "verification", Check: check, Verdict: "pass", Summary: "Test fixture pass", Evidence: f.artifact(t)})
	}
	f.acmd(t, f.machine, "review", aID, ReviewInput{Target: target, Kind: "machine", Verdict: "pass", Summary: "Test fixture reviewed", Evidence: f.artifact(t)})
	if f.attempt(t, aID).Stage != "human" {
		t.Fatal("passing reports did not advance candidate")
	}
}
func reject(t *testing.T, f *fixture, u User, c Command, status int) {
	t.Helper()
	_, err := f.s.command(context.Background(), u, idKey(), c)
	p, ok := err.(*problem)
	if !ok || p.Status != status {
		t.Fatalf("wanted status %d, got %v", status, err)
	}
}
func TestReviewRevisionAndAcceptance(t *testing.T) {
	f := setup(t)
	aID := f.candidate(t)
	a := f.attempt(t, aID)
	reject(t, f, f.author, Command{"advance", a.ID, a.Revision, "", []byte(`{}`)}, 422)
	f.pass(t, aID)
	oldTarget := f.target(t, aID)
	f.acmd(t, f.reviewer, "review", aID, ReviewInput{Target: oldTarget, Kind: "human", Verdict: "evidence", Summary: "Need retained sharing measurements"})
	f.acmd(t, f.author, "resume", aID, map[string]any{})
	f.acmd(t, f.author, "experiment", aID, Experiment{"supported", "New raw measurements", f.artifact(t), "test hardware", "fixture 1 plus sharing", strings.Repeat("a", 40)})
	f.acmd(t, f.author, "candidate", aID, Patch{strings.Repeat("c", 40), f.artifact(t), "Revised fixture"})
	a = f.attempt(t, aID)
	reject(t, f, f.author, Command{"advance", a.ID, a.Revision, "", []byte(`{}`)}, 422)
	reject(t, f, f.verifier, Command{"review", a.ID, a.Revision, "", []byte(jsonText(ReviewInput{Target: oldTarget, Kind: "verification", Check: "correctness", Verdict: "pass", Summary: "Old target", Evidence: f.artifact(t)}))}, 409)
	f.pass(t, aID)
	f.acmd(t, f.reviewer, "review", aID, ReviewInput{Target: f.target(t, aID), Kind: "human", Verdict: "accept", Summary: "Evidence meets the pinned task requirements"})
	if a = f.attempt(t, aID); a.Stage != "accepted" {
		t.Fatalf("stage %s", a.Stage)
	}
	state, err := f.s.snapshot(f.author)
	must(t, err)
	if len(state.Candidates) != 2 || len(state.Reviews) != 10 {
		t.Fatalf("history lost: %d candidates, %d reviews", len(state.Candidates), len(state.Reviews))
	}
}
func TestRefutationKeepsEvidence(t *testing.T) {
	f := setup(t)
	r := cmd(t, f, f.author, "claim", f.taskReady(t), 0, map[string]any{}, "")
	f.acmd(t, f.author, "thesis", r.ID, Thesis{"idea", "source", "test", "no gain", "memory"})
	h := f.artifact(t)
	f.acmd(t, f.author, "experiment", r.ID, Experiment{"refuted", "The optimization makes this workload slower", h, "host", "fixture", strings.Repeat("a", 40)})
	a := f.attempt(t, r.ID)
	if a.Stage != "done" || a.Outcome != "refuted" || !strings.Contains(string(a.Experiment), h) {
		t.Fatal("negative evidence lost")
	}
	var state string
	must(t, f.s.db.QueryRow(`SELECT state FROM tasks WHERE id=?`, f.task).Scan(&state))
	if state != "done" {
		t.Fatal(state)
	}
}
func TestClaimsRaceAcrossConnections(t *testing.T) {
	f := setup(t)
	task := f.taskReady(t)
	var path string
	rows, err := f.s.db.Query(`PRAGMA database_list`)
	must(t, err)
	for rows.Next() {
		var n int
		var name string
		must(t, rows.Scan(&n, &name, &path))
	}
	rows.Close()
	second, err := openStore(path)
	must(t, err)
	defer second.db.Close()
	second.now = f.s.now
	start := make(chan struct{})
	results := make(chan error, 2)
	var wg sync.WaitGroup
	for i, s := range []*Store{f.s, second} {
		wg.Add(1)
		go func(i int, s *Store) {
			defer wg.Done()
			<-start
			u := f.author
			if i == 1 {
				u = f.other
			}
			_, e := s.command(context.Background(), u, idKey(), Command{Op: "claim", ID: task, Data: []byte(`{}`)})
			results <- e
		}(i, s)
	}
	close(start)
	wg.Wait()
	close(results)
	wins := 0
	for e := range results {
		if e == nil {
			wins++
		} else if p, ok := e.(*problem); !ok || p.Status != 409 {
			t.Fatal(e)
		}
	}
	if wins != 1 {
		t.Fatalf("%d winners", wins)
	}
}
func TestExpiryFencesOldWriterAndPreservesThesis(t *testing.T) {
	f := setup(t)
	r := cmd(t, f, f.author, "claim", f.taskReady(t), 0, map[string]any{}, "")
	f.acmd(t, f.author, "thesis", r.ID, Thesis{"keep this", "source", "test", "fail", "risks"})
	old := f.attempt(t, r.ID)
	f.now = f.now.Add(4 * time.Hour)
	next := cmd(t, f, f.other, "claim", f.task, 0, map[string]any{}, "")
	if next.ID == r.ID {
		t.Fatal("old attempt reused")
	}
	a := f.attempt(t, r.ID)
	if a.Stage != "interrupted" || !strings.Contains(string(a.Thesis), "keep this") {
		t.Fatal("history lost")
	}
	reject(t, f, f.author, Command{"heartbeat", old.ID, a.Revision, old.LeaseToken, []byte(`{}`)}, 410)
}
func TestLeaseRenewalWindowAndCeiling(t *testing.T) {
	f := setup(t)
	start := f.now
	claim := cmd(t, f, f.author, "claim", f.taskReady(t), 0, struct{}{}, "")
	a := f.attempt(t, claim.ID)
	if a.LeaseUntil != start.Add(4*time.Hour).Unix() || a.LeaseMax != start.Add(24*time.Hour).Unix() {
		t.Fatal("unexpected initial work window")
	}
	for elapsed := 3 * time.Hour; elapsed < 24*time.Hour; elapsed += 3 * time.Hour {
		f.now = start.Add(elapsed)
		f.acmd(t, f.author, "heartbeat", a.ID, struct{}{})
		a = f.attempt(t, a.ID)
		if a.LeaseUntil != min(f.now.Add(4*time.Hour).Unix(), start.Add(24*time.Hour).Unix()) {
			t.Fatal("renewal must extend from now up to the original ceiling")
		}
	}
}

func TestIdempotencyReplaysLostResponseAndRejectsReuse(t *testing.T) {
	f := setup(t)
	task := f.taskReady(t)
	c := Command{Op: "claim", ID: task, Data: []byte(`{}`)}
	key := idKey()
	first, err := f.s.command(context.Background(), f.author, key, c)
	must(t, err)
	same, err := f.s.command(context.Background(), f.author, key, c)
	must(t, err)
	if first != same {
		t.Fatal("retry did not replay exact result")
	}
	c.Op = "release"
	_, err = f.s.command(context.Background(), f.author, key, c)
	if p, ok := err.(*problem); !ok || p.Status != 409 {
		t.Fatal(err)
	}
	var n int
	must(t, f.s.db.QueryRow(`SELECT count(*) FROM attempts`).Scan(&n))
	if n != 1 {
		t.Fatal("duplicate attempt")
	}
}
func TestPolicyPinningAndPermissions(t *testing.T) {
	f := setup(t)
	task := f.taskReady(t)
	p := defaultPolicy()
	p.RequiredChecks = append(p.RequiredChecks, "new-check")
	p.LeaseMinutes = 5
	reject(t, f, f.author, Command{Op: "policy", Revision: 1, Data: []byte(jsonText(p))}, 403)
	cmd(t, f, f.admin, "policy", "", 1, p, "")
	cmd(t, f, f.author, "claim", task, 0, map[string]any{}, "")
	state, err := f.s.snapshot(f.author)
	must(t, err)
	if state.Tasks[0].PolicyID != 1 || state.Attempts[0].LeaseUntil != f.now.Add(5*time.Minute).Unix() {
		t.Fatal("task must keep its research policy and start its lease under the current assignment limits")
	}
	p.RequiredChecks = nil
	if p.validate() == nil {
		t.Fatal("empty checks accepted")
	}
}
func TestAuthorCannotApproveOrCertify(t *testing.T) {
	f := setup(t)
	aID := f.candidate(t)
	a := f.attempt(t, aID)
	d := ReviewInput{Target: f.target(t, aID), Kind: "verification", Check: "correctness", Verdict: "pass", Summary: "Trust me", Evidence: f.artifact(t)}
	reject(t, f, f.author, Command{"review", a.ID, a.Revision, "", []byte(jsonText(d))}, 403)
	f.pass(t, aID)
	a = f.attempt(t, aID)
	d.Kind = "human"
	d.Verdict = "accept"
	reject(t, f, f.author, Command{"review", a.ID, a.Revision, "", []byte(jsonText(d))}, 403)
}
func TestFailedCheckAndBlockingFindingCannotAdvance(t *testing.T) {
	f := setup(t)
	aID := f.candidate(t)
	d := ReviewInput{Target: f.target(t, aID), Kind: "verification", Check: "correctness", Verdict: "fail", Summary: "Semantic mismatch", Evidence: f.artifact(t)}
	f.acmd(t, f.verifier, "review", aID, d)
	a := f.attempt(t, aID)
	reject(t, f, f.author, Command{"advance", a.ID, a.Revision, "", []byte(`{}`)}, 422)
	d.Kind = "machine"
	d.Verdict = "pass"
	d.Findings = []Finding{{"ownership", "blocking", "leak", "trace"}}
	reject(t, f, f.machine, Command{"review", a.ID, a.Revision, "", []byte(jsonText(d))}, 422)
}
func TestHTTPAuthCSRFAndRevocation(t *testing.T) {
	f := setup(t)
	_, token, err := f.s.addUser("API user", "contributor")
	must(t, err)
	h := (&Server{store: f.s}).handler()
	request := func(method, path, body, auth, origin string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, path, strings.NewReader(body))
		r.Host = "localhost:8080"
		if auth != "" {
			r.Header.Set("Authorization", "Bearer "+auth)
		}
		if origin != "" {
			r.Header.Set("Origin", origin)
		}
		r.Header.Set("Idempotency-Key", idKey())
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w
	}
	if w := request("GET", "/api/v1/state", "", "", ""); w.Code != 401 {
		t.Fatal(w.Code)
	}
	if w := request("POST", "/api/v1/commands", `{"op":"propose","data":{"title":"test","body":"test"}}`, "", "https://evil.test"); w.Code != 403 {
		t.Fatal(w.Code)
	}
	if w := request("GET", "/api/v1/state", "", token, ""); w.Code != 200 {
		t.Fatal(w.Body.String())
	}
	_, err = f.s.db.Exec(`UPDATE credentials SET revoked=1 WHERE hash=?`, digest([]byte(token)))
	must(t, err)
	if w := request("GET", "/api/v1/state", "", token, ""); w.Code != 401 {
		t.Fatal(w.Code)
	}
	must(t, f.s.devUsers())
	dev := (&Server{store: f.s, dev: true}).handler()
	r := httptest.NewRequest("GET", "http://attacker.test/", nil)
	w := httptest.NewRecorder()
	dev.ServeHTTP(w, r)
	if w.Code != 403 {
		t.Fatal("dev DNS rebinding allowed")
	}
}
func TestStorePersistsAcrossRestart(t *testing.T) {
	path := filepath.Join(t.TempDir(), "persist.db")
	s, err := openStore(path)
	must(t, err)
	must(t, s.init())
	u, token, err := s.addUser("persistent", "contributor")
	must(t, err)
	h, err := s.upload(u, []byte("persist this"), "text/plain")
	must(t, err)
	must(t, s.db.Close())
	s, err = openStore(path)
	must(t, err)
	defer s.db.Close()
	got, err := s.authenticate(token)
	must(t, err)
	if got.ID != u.ID {
		t.Fatal("identity lost")
	}
	var b []byte
	must(t, s.db.QueryRow(`SELECT body FROM artifacts WHERE hash=?`, h).Scan(&b))
	if string(b) != "persist this" {
		t.Fatal("evidence lost")
	}
	info, err := os.Stat(path)
	must(t, err)
	if info.Mode().Perm()&0077 != 0 {
		t.Fatal("database not private")
	}
}

func TestSwarmProposalAndUsageBoundaries(t *testing.T) {
	f := setup(t)
	p := cmd(t, f, f.author, "propose", "", 0, map[string]string{"title": "Axis optimization", "body": "Compare two implementations"}, "")
	assess := Command{"assess_proposal", p.ID, p.Revision, "", []byte(`{"recommendation":"pursue","reason":"well scoped"}`)}
	reject(t, f, f.author, assess, 403)
	cmd(t, f, f.other, "assess_proposal", p.ID, p.Revision, AssessmentInput{"pursue", "well scoped"}, "")
	cmd(t, f, f.other, "assess_proposal", p.ID, p.Revision, AssessmentInput{"revise", "pin the workload"}, "")
	st, err := f.s.snapshot(f.author)
	must(t, err)
	if len(st.Assessments) != 1 || st.Assessments[0].Recommendation != "revise" {
		t.Fatal("peer counted twice")
	}
	open := Command{"open_investigation", p.ID, p.Revision, "", []byte(jsonText(Investigation{strings.Repeat("a", 40)}))}
	cmd(t, f, f.reviewer, "proposal_decide", p.ID, p.Revision, map[string]string{"decision": "deferred", "reason": "awaiting workload"}, "")
	reject(t, f, f.other, open, 409)
	open.Revision++
	reject(t, f, f.other, open, 422)
	revised := cmd(t, f, f.author, "proposal_revise", p.ID, open.Revision, map[string]string{"title": "Axis optimization", "body": "Compare two implementations on a pinned workload"}, "")
	open.Revision = revised.Revision
	assignment, err := f.s.command(t.Context(), f.other, idKey(), open)
	must(t, err)
	st, err = f.s.snapshot(f.other)
	must(t, err)
	if len(st.Tasks) != 1 || st.Tasks[0].ID != assignment.ID || st.Tasks[0].Body != "Compare two implementations on a pinned workload" {
		t.Fatal("task does not match approved scope")
	}
	open.Revision = st.Proposals[0].Revision
	reject(t, f, f.verifier, open, 409)
	cmd(t, f, f.author, "report_usage", "", 0, map[string]any{"session": "run", "input_tokens": 100, "output_tokens": 20}, "")
	reject(t, f, f.author, Command{"report_usage", "", 0, "", []byte(jsonText(map[string]any{"session": "run", "input_tokens": 120, "output_tokens": 10}))}, 409)
	reject(t, f, f.author, Command{"report_usage", "", 0, "", []byte(jsonText(map[string]any{"session": "other", "input_tokens": -1, "output_tokens": 0}))}, 422)
	st, err = f.s.snapshot(f.other)
	must(t, err)
	if st.Usage.Pool != (TokenCounts{100, 20}) {
		t.Fatal("invalid report changed usage")
	}
}

func TestSelectionRespondsToNewVerification(t *testing.T) {
	f := setup(t)
	a := f.candidate(t)
	f.pass(t, a)
	report := ReviewInput{Target: f.target(t, a), Kind: "verification", Check: "correctness", Verdict: "fail", Summary: "Independent rerun failed", Evidence: f.artifact(t)}
	f.acmd(t, f.verifier, "review", a, report)
	if f.attempt(t, a).Stage != "machine" {
		t.Fatal("failing rerun left candidate in selection queue")
	}
	report.Verdict = "pass"
	report.Summary = "Reproduced passing result"
	f.acmd(t, f.verifier, "review", a, report)
	if f.attempt(t, a).Stage != "human" {
		t.Fatal("passing rerun did not restore selection eligibility")
	}
}
