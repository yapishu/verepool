package main

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestPublicProgress(t *testing.T) {
	f := setup(t)
	candidate := f.candidate(t)
	claim := cmd(t, f, f.other, "claim", f.taskReady(t), 0, struct{}{}, "")
	for i := 0; i < 7; i++ {
		f.taskReady(t)
	}
	overview, err := f.s.overview(t.Context(), rankBy("", ""))
	must(t, err)
	if overview.Queues[0].Count != 7 || len(overview.Queues[0].Tasks) != 6 || overview.Queues[1].Count != 1 || overview.Queues[1].Tasks[0].Contributor != f.other.Name || overview.Queues[2].Count != 1 {
		t.Fatalf("unexpected queues: %+v", overview.Queues)
	}
	f.pass(t, candidate)
	handler := (&Server{store: f.s}).handler()
	for _, path := range []string{"/", "/overview"} {
		response := httptest.NewRecorder()
		handler.ServeHTTP(response, httptest.NewRequest(http.MethodGet, path, nil))
		html := response.Body.String()
		for _, wanted := range []string{"Ready to claim", "Recent activity", "Measure dispatch", "verification · pass", "Ready for selection"} {
			if response.Code != 200 || !strings.Contains(html, wanted) {
				t.Fatalf("%s missing %q (status %d)", path, wanted, response.Code)
			}
		}
		for _, private := range []string{claim.Lease, f.target(t, candidate), f.artifact(t), "Preserve Nock semantics and inspect resource costs.", "Fixture patch"} {
			if strings.Contains(html, private) {
				t.Fatalf("private data on %s", path)
			}
		}
	}
	f.now = f.now.Add(4 * time.Hour)
	overview, err = f.s.overview(t.Context(), rankBy("", ""))
	must(t, err)
	if overview.Queues[0].Count != 8 || overview.Queues[1].Count != 0 {
		t.Fatal("expired task still in progress")
	}
	var stage string
	must(t, f.s.db.QueryRow("SELECT stage FROM attempts WHERE id=?", claim.ID).Scan(&stage))
	if stage != "assigned" {
		t.Fatal("public read modified attempt")
	}
	for _, path := range []string{"/api/v1/state", "/api/v1/attempts/" + candidate + "/packet", "/api/v1/artifacts/" + f.artifact(t)} {
		response := httptest.NewRecorder()
		handler.ServeHTTP(response, httptest.NewRequest(http.MethodGet, path, nil))
		if response.Code != 401 {
			t.Fatalf("private %s returned %d", path, response.Code)
		}
	}
}
