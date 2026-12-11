package main

import (
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
)

func TestContributorHistoryAndLeaderboard(t *testing.T) {
	f := setup(t)
	candidate := f.candidate(t)
	f.pass(t, candidate)
	f.acmd(t, f.reviewer, "review", candidate, ReviewInput{Kind: "human", Verdict: "accept", Target: f.target(t, candidate), Summary: "private verdict rationale"})
	cmd(t, f, f.author, "set_nickname", "", 0, NicknameInput{"Quiet Finch"}, "")
	for i := 0; i < 35; i++ {
		cmd(t, f, f.other, "propose", "", 0, map[string]string{"title": "Peer idea " + strconv.Itoa(i), "body": "private scope"}, "")
	}
	h := (&Server{store: f.s}).handler()
	get := func(path string, status int) string {
		t.Helper()
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest(http.MethodGet, path, nil))
		if w.Code != status {
			t.Fatalf("%s: HTTP %d", path, w.Code)
		}
		return w.Body.String()
	}
	overview := get("/overview", 200)
	first := strings.Index(overview, `href="/contributors/`+f.author.ID+`">Quiet Finch`)
	if !strings.Contains(overview, "Leaderboard") || first < 0 || strings.Count(overview, "<time ") != 6 {
		t.Fatal("overview lacks linked rankings or six recent events")
	}
	leaders, err := f.s.leaderboard(t.Context(), rankBy("", ""))
	must(t, err)
	if len(leaders) == 0 || leaders[0].ID != f.author.ID || leaders[0].Accepted != 1 || leaders[0].Experiments != 1 || leaders[0].Candidates != 1 {
		t.Fatal("accepted patch not ranked under its author")
	}
	profile := get("/contributors/"+f.author.ID, 200)
	for _, text := range []string{"Quiet Finch", "Accepted patches", "Reported experiment", "supported", "Submitted patch", "No measured token counts"} {
		if !strings.Contains(profile, text) {
			t.Fatalf("profile missing %q", text)
		}
	}
	for _, private := range []string{"Peer idea", "private verdict rationale", f.artifact(t), f.target(t, candidate), "Fixture patch"} {
		if strings.Contains(profile, private) {
			t.Fatalf("unexpected private or peer detail: %q", private)
		}
	}
	p, err := f.s.contributorProfile(t.Context(), f.other.ID, 0)
	must(t, err)
	if len(p.Updates) != 30 || p.Next == 0 {
		t.Fatal("missing history pagination")
	}
	older := get("/contributors/"+f.other.ID+"?before="+strconv.FormatInt(p.Next, 10), 200)
	if strings.Count(older, "<time ") != 5 || strings.Contains(older, "Peer idea 34") {
		t.Fatal("incorrect older history")
	}
	get("/contributors/"+f.other.ID+"?before=-1", 422)
	get("/contributors/unknown", 404)
	empty := get("/contributors/"+f.admin.ID, 200)
	if !strings.Contains(empty, f.admin.Name) {
		t.Fatal("contributor not found")
	}
}

func TestClaimedProposalsCreditAuthorOncePerIdea(t *testing.T) {
	f := setup(t)
	task := f.taskReady(t)
	var proposal string
	must(t, f.s.db.QueryRow("SELECT proposal_id FROM tasks WHERE id=?", task).Scan(&proposal))
	related := cmd(t, f, f.admin, "task", "", 0, Assignment{Proposal: proposal, Title: "Another workload", Body: "Measure the same idea", Baseline: strings.Repeat("a", 40)}, "")
	claim := cmd(t, f, f.other, "claim", task, 0, struct{}{}, "")
	cmd(t, f, f.other, "release", claim.ID, claim.Revision, struct{}{}, claim.Lease)
	cmd(t, f, f.verifier, "claim", task, 0, struct{}{}, "")
	cmd(t, f, f.other, "claim", related.ID, 0, struct{}{}, "")
	cmd(t, f, f.author, "claim", f.taskReady(t), 0, struct{}{}, "")
	f.taskReady(t) // An open assignment alone earns no credit.
	cmd(t, f, f.other, "propose", "", 0, map[string]string{"title": "Unclaimed idea", "body": "Open for investigation."}, "")

	for _, tc := range []struct {
		direction string
		want      User
		claimed   int
	}{{"desc", f.author, 2}, {"asc", f.other, 0}} {
		leaders, err := f.s.leaderboard(t.Context(), rankBy("claimed", tc.direction))
		must(t, err)
		if len(leaders) != 2 || leaders[0].ID != tc.want.ID || leaders[0].ClaimedProposals != tc.claimed {
			t.Fatalf("unexpected %s ranking: %+v", tc.direction, leaders)
		}
	}

	w := httptest.NewRecorder()
	(&Server{store: f.s}).handler().ServeHTTP(w, httptest.NewRequest("GET", "/overview?sort=claimed", nil))
	if w.Code != 200 || !strings.Contains(w.Body.String(), `sort=claimed&amp;dir=asc#leaderboard">Claimed proposals ↓`) {
		t.Fatal("missing sortable claimed proposals column")
	}
}

func TestLeaderboardOrderingAndAssignmentLinks(t *testing.T) {
	f := setup(t)
	task := f.taskReady(t)
	for i := 0; i < 7; i++ {
		u, _, err := f.s.addUser("worker-"+strconv.Itoa(i), "contributor")
		must(t, err)
		cmd(t, f, u, "report_usage", "", 0, map[string]any{"session": "meter", "input_tokens": i * 10, "output_tokens": i}, "")
	}
	leaders, err := f.s.leaderboard(t.Context(), rankBy("tokens", "desc"))
	must(t, err)
	if len(leaders) != 5 || leaders[0].Name != "worker-6" || leaders[0].Tokens() != 66 {
		t.Fatal("token sort must cover the whole campaign")
	}
	leaders, err = f.s.leaderboard(t.Context(), rankBy("tokens", "asc"))
	must(t, err)
	if leaders[0].Name != "worker-0" || leaders[0].MeteredSessions != 1 {
		t.Fatal("measured zeros sort before unreported totals")
	}
	h := (&Server{store: f.s}).handler()
	get := func(path, token string) *httptest.ResponseRecorder {
		r := httptest.NewRequest("GET", path, nil)
		if token != "" {
			r.Header.Set("Authorization", "Bearer "+token)
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w
	}
	w := get("/?sort=tokens&dir=desc", "")
	if w.Code != 200 || !strings.Contains(w.Body.String(), `href="/tasks/`+task+`"`) || !strings.Contains(w.Body.String(), "sort=tokens&amp;dir=asc") || !strings.Contains(w.Body.String(), `aria-sort="descending"`) {
		t.Fatal("missing assignment or sort link")
	}
	w = get("/tasks/"+task, "")
	if w.Code != 200 || !strings.Contains(w.Body.String(), `<pool-handoff kind="task" record="`+task+`"`) || strings.Contains(w.Body.String(), "Preserve Nock semantics") {
		t.Fatal("invalid public assignment")
	}
	_, token, err := f.s.addUser("signed-in", "contributor")
	must(t, err)
	w = get("/tasks/"+task, token)
	if w.Code != 302 || w.Header().Get("Location") != "/#task/"+task {
		t.Fatal("signed in task link does not reach workspace")
	}
	if w = get("/tasks/missing", ""); w.Code != 404 {
		t.Fatal("missing task status")
	}
}
