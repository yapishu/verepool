package main

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestPublicMetrics(t *testing.T) {
	f := setup(t)
	h := (&Server{store: f.s}).handler()
	get := func(path string, code int, dest any) {
		t.Helper()
		req := httptest.NewRequest("GET", "/api/v1/metrics"+path, nil)
		req.Header.Set("Origin", "https://charts.example")
		w := httptest.NewRecorder()
		h.ServeHTTP(w, req)
		if w.Code != code || w.Header().Get("Access-Control-Allow-Origin") != "*" {
			t.Fatalf("%s: HTTP %d", path, w.Code)
		}
		if strings.Contains(w.Body.String(), "private-session") || strings.Contains(w.Body.String(), "private body") {
			t.Fatal("public response contains private campaign data")
		}
		if dest != nil {
			must(t, json.NewDecoder(w.Body).Decode(dest))
		}
	}
	var empty poolMetrics
	get("", 200, &empty)
	if empty.ByModel == nil || empty.Contributions == nil || len(empty.ByContributor) != 0 {
		t.Fatal("invalid empty pool metrics")
	}
	cmd(t, f, f.author, "propose", "", 0, map[string]string{"title": "private body", "body": "private body"}, "")
	start := time.Date(2026, 12, 2, 23, 59, 0, 0, time.UTC)
	f.now = start
	const session = "private-session"
	report := func(u User, data map[string]any) Command {
		t.Helper()
		data["session"] = session
		c := Command{Op: "report_usage", Data: json.RawMessage(jsonText(data))}
		key := idKey()
		for i := 0; i < 2; i++ {
			_, err := f.s.command(context.Background(), u, key, c)
			must(t, err)
		}
		return c
	}
	model := "provider/model-v2"
	report(f.author, map[string]any{"model": model})
	report(f.author, map[string]any{"input_tokens": 100, "output_tokens": 10})
	report(f.other, map[string]any{"input_tokens": 13, "output_tokens": 2})
	f.now = start.Add(time.Minute)
	c := report(f.author, map[string]any{"input_tokens": 170, "output_tokens": 19})
	_, err := f.s.command(context.Background(), f.author, idKey(), c)
	must(t, err)
	for _, tc := range []struct {
		fields map[string]any
		status int
	}{
		{map[string]any{"model": "another"}, 409}, {map[string]any{"input_tokens": 169, "output_tokens": 19}, 409},
		{map[string]any{"model": "free text: private"}, 422}, {map[string]any{"input_tokens": 123}, 422},
	} {
		tc.fields["session"] = session
		reject(t, f, f.author, Command{Op: "report_usage", Data: json.RawMessage(jsonText(tc.fields))}, tc.status)
	}
	var all poolMetrics
	get("", 200, &all)
	if all.Input != 183 || all.Output != 21 || all.ByModel[model].Reports != 4 || all.ByModel["(unreported)"].Input != 13 || all.ByContributor[f.author.ID].Input != 170 || all.Contributions["propose"] != 1 {
		t.Fatalf("wrong totals: %s", jsonText(all))
	}
	var series struct{ Buckets []metricsBucket }
	get("/series?bucket=day&from=2026-12-01T00:00:00Z&to=2026-12-04T00:00:00Z", 200, &series)
	if len(series.Buckets) != 3 || series.Buckets[0].Input != 0 || series.Buckets[1].Input != 113 || series.Buckets[2].Input != 70 || series.Buckets[2].Output != 9 || series.Buckets[2].Start != "2026-12-03T00:00:00Z" {
		t.Fatalf("wrong daily deltas: %s", jsonText(series))
	}
	get("/series?bucket=hour&from=2026-12-02T23:00:00Z&to=2026-12-03T00:00:00Z", 200, &series)
	if len(series.Buckets) != 1 || series.Buckets[0].Input != 113 {
		t.Fatal("wrong hourly boundary")
	}
	get("/series?bucket=month", 200, &series)
	if len(series.Buckets) != 30 || series.Buckets[29].Input != 183 {
		t.Fatal("wrong monthly defaults")
	}
	for _, q := range []string{"bucket=invalid", "from=no", "to=2026-12-01T01:01:00Z", "from=2000-01-01T00:00:00Z", "from=2027-01-01T00:00:00Z"} {
		get("/series?"+q, 422, nil)
	}
}

func TestMetricsUsageHistoryMigration(t *testing.T) {
	path := filepath.Join(t.TempDir(), "campaign.db")
	s, err := openStore(path)
	must(t, err)
	must(t, s.init())
	u, _, err := s.addUser("worker", "contributor")
	must(t, err)
	_, err = s.db.Exec(`DROP TABLE usage_samples; DROP TABLE usage_session_models; PRAGMA user_version=1`)
	must(t, err)
	for i, counts := range []TokenCounts{{10, 2}, {16, 4}} {
		body := jsonText(map[string]any{"data": map[string]any{"session": "test", "input_tokens": counts.Input, "output_tokens": counts.Output, "model": "ignored-field"}})
		_, err = s.db.Exec(`INSERT INTO events(actor,entity,action,body,created) VALUES (?,?,'report_usage',?,?)`, u.ID, u.ID, body, stamp(time.Date(2026, 7, 1+i, 0, 0, 0, 0, time.UTC)))
		must(t, err)
	}
	_, err = s.db.Exec(`INSERT INTO token_usage VALUES (?,'test',16,4)`, u.ID)
	must(t, err)
	must(t, s.db.Close())
	for i := 0; i < 2; i++ {
		s, err = openStore(path)
		must(t, err)
		m := emptyMetrics()
		must(t, s.readMetrics(context.Background(), "", "", "", map[string]*poolMetrics{"": &m}))
		if m.ByModel["(unreported)"].Reports != 2 || len(m.ByModel) != 1 || m.Input != 16 || m.Output != 4 {
			t.Fatal("migration miscounted usage")
		}
		var delta int64
		must(t, s.db.QueryRow(`SELECT input_tokens FROM usage_samples WHERE created='2026-07-02T00:00:00Z'`).Scan(&delta))
		if delta != 6 {
			t.Fatal("migration lost the report timestamp")
		}
		must(t, s.db.Close())
	}
}
