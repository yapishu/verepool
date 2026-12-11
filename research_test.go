package main

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestResearchHistoryAndFollowup(t *testing.T) {
	f := setup(t)
	attempt := cmd(t, f, f.author, "claim", f.taskReady(t), 0, map[string]any{}, "").ID
	thesis := Thesis{"shared subtrees", "paper §2", "paired Dojo runs", "flat timing", "memory"}
	experiment := Experiment{"supported", "initial result", f.artifact(t), "fixture machine", "Dojo", strings.Repeat("a", 40)}
	f.acmd(t, f.author, "thesis", attempt, thesis)
	f.acmd(t, f.author, "experiment", attempt, experiment)
	thesis.Hypothesis = "changed hypothesis"
	f.acmd(t, f.author, "thesis", attempt, thesis)
	experiment.Summary = "flat on replay"
	experiment.Outcome = "inconclusive"
	f.acmd(t, f.author, "experiment", attempt, experiment)
	ctx := context.Background()
	page, err := f.s.research(ctx, 0, 0, "", "")
	must(t, err)
	if len(page.Results) != 2 || page.Results[0].Thesis.Hypothesis != thesis.Hypothesis || page.Results[1].Thesis.Hypothesis != "shared subtrees" {
		t.Fatalf("wrong publication history: %+v", page)
	}
	source := page.Results[0]
	page, err = f.s.research(ctx, 0, source.ID, "SHARED", "supported")
	must(t, err)
	if len(page.Results) != 1 || page.Results[0].Experiment.Summary != "initial result" {
		t.Fatal(page)
	}
	input := map[string]any{"source_experiment": source.ID, "title": "Repeat on arm64", "body": "Independent replication"}
	proposal := cmd(t, f, f.other, "propose", "", 0, input, "")
	cmd(t, f, f.other, "proposal_revise", proposal.ID, 1, map[string]string{"title": "Repeat on another host", "body": "Independent replication"}, "")
	state, err := f.s.snapshot(f.author)
	must(t, err)
	found := false
	for _, p := range state.Proposals {
		if p.ID == proposal.ID && p.Source == source.ID {
			found = true
		}
	}
	if !found {
		t.Fatal("missing follow-up source")
	}
	cmd(t, f, f.admin, "proposal_decide", proposal.ID, 2, map[string]string{"decision": "ready", "reason": "Replicate"}, "")
	task := cmd(t, f, f.admin, "task", "", 0, map[string]any{"title": "Replication", "body": "Test the new host", "baseline": experiment.Baseline, "proposal": proposal.ID}, "")
	claim := cmd(t, f, f.other, "claim", task.ID, 0, map[string]any{}, "")
	_, token, err := f.s.addUser("packet-reader", "verifier")
	must(t, err)
	req := httptest.NewRequest("GET", "/api/v1/attempts/"+claim.ID+"/packet", nil)
	req.Header.Set("Authorization", "Bearer "+token)
	w := httptest.NewRecorder()
	(&Server{store: f.s}).handler().ServeHTTP(w, req)
	var packet struct {
		Source  int64   `json:"source_experiment"`
		Attempt Attempt `json:"attempt"`
	}
	must(t, json.NewDecoder(w.Body).Decode(&packet))
	if w.Code != 200 || packet.Source != source.ID || packet.Attempt.LeaseToken != "" {
		t.Fatalf("incorrect handoff: %+v", packet)
	}
	input["source_experiment"] = source.ID + 100
	reject(t, f, f.other, Command{Op: "propose", Data: json.RawMessage(jsonText(input))}, 422)
}

func TestResearchAccessAndCursor(t *testing.T) {
	f := setup(t)
	_, token, err := f.s.addUser("reader", "contributor")
	must(t, err)
	a := f.candidate(t)
	// More publications than the activity feed can hold, all at one timestamp.
	_, err = f.s.db.Exec(`WITH RECURSIVE n(i) AS (VALUES(1) UNION ALL SELECT i+1 FROM n WHERE i<100)
	INSERT INTO events(actor,entity,action,body,created) SELECT e.actor,e.entity,e.action,e.body,e.created
	FROM events e,n WHERE e.action='experiment' AND entity=?`, a)
	must(t, err)
	h := (&Server{store: f.s}).handler()
	get := func(path, key string, code int) *httptest.ResponseRecorder {
		r := httptest.NewRequest("GET", path, nil)
		if key != "" {
			r.Header.Set("Authorization", "Bearer "+key)
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != code {
			t.Fatalf("%s: %d %s", path, w.Code, w.Body.String())
		}
		return w
	}
	get("/api/v1/research", "", 401)
	get("/api/v1/research/0", token, 422)
	get("/api/v1/research/99999", token, 404)
	path := "/api/v1/research?outcome=supported"
	seen := map[int64]bool{}
	for {
		var page researchPage
		must(t, json.NewDecoder(get(path, token, 200).Body).Decode(&page))
		for _, p := range page.Results {
			if seen[p.ID] {
				t.Fatal("duplicate result")
			}
			seen[p.ID] = true
		}
		if page.Next == 0 {
			break
		}
		path = "/api/v1/research?outcome=supported&before=" + jsonText(page.Next)
	}
	if len(seen) != 101 {
		t.Fatal(len(seen))
	}
}
