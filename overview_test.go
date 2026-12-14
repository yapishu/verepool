package main

import (
	"encoding/json"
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

func TestGuestWorkspace(t *testing.T) {
	f := setup(t)
	candidate := f.candidate(t)
	f.pass(t, candidate)
	task := f.taskReady(t)
	claim := cmd(t, f, f.other, "claim", task, 0, struct{}{}, "")
	handler := (&Server{store: f.s}).handler()
	private := []string{claim.Lease, f.target(t, candidate), f.artifact(t), "Fixture patch", "lease_token", "next_action"}
	read := func(path string) string {
		t.Helper()
		response := httptest.NewRecorder()
		handler.ServeHTTP(response, httptest.NewRequest("GET", path, nil))
		body := response.Body.String()
		if response.Code != 200 || !strings.Contains(body, "Fixture only") {
			t.Fatalf("missing published experiment on %s (status %d)", path, response.Code)
		}
		for _, value := range private {
			if strings.Contains(body, value) {
				t.Fatalf("private field on %s", path)
			}
		}
		return body
	}
	board := read("/workspace")
	if !strings.Contains(board, "Test fixture pass") || !strings.Contains(board, "Measure dispatch") {
		t.Fatal("guest workspace missing reviews or assignments")
	}
	var page researchPage
	must(t, json.Unmarshal([]byte(read("/workspace/research?outcome=supported")), &page))
	read("/workspace/research/" + jsonText(page.Results[0].ID))
	f.now = f.now.Add(4 * time.Hour)
	var view State
	must(t, json.Unmarshal([]byte(read("/workspace")), &view))
	for _, item := range view.Tasks {
		if item.ID == task && item.State != "ready" {
			t.Fatal("expired task still appears assigned")
		}
	}
	var stage string
	must(t, f.s.db.QueryRow("SELECT stage FROM attempts WHERE id=?", claim.ID).Scan(&stage))
	if stage != "assigned" {
		t.Fatal("guest read persisted lease expiry")
	}
}

func TestPublicAbout(t *testing.T) {
	f := setup(t)
	handler := (&Server{store: f.s}).handler()
	for _, page := range []struct{ path, contentType, link string }{
		{"/", "text/html", `href="/about"`},
		{"/about", "text/html", `src="/static/pool.svg"`},
		{"/static/pool.svg", "image/svg+xml", "<svg"},
	} {
		response := httptest.NewRecorder()
		handler.ServeHTTP(response, httptest.NewRequest(http.MethodGet, page.path, nil))
		if response.Code != http.StatusOK || !strings.HasPrefix(response.Header().Get("Content-Type"), page.contentType) || !strings.Contains(response.Body.String(), page.link) {
			t.Fatalf("%s missing %q (status %d, type %q)", page.path, page.link, response.Code, response.Header().Get("Content-Type"))
		}
	}
}
