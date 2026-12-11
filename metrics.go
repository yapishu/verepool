package main

import (
	"context"
	"net/http"
	"time"
)

type modelMetrics struct {
	TokenCounts
	Reports int64 `json:"reports"`
}

type contributionMetrics struct {
	TokenCounts
	Contributions map[string]int64 `json:"contributions"`
}

type contributorMetrics struct {
	contributionMetrics
	Name string `json:"name"`
}

type poolMetrics struct {
	contributionMetrics
	ByModel       map[string]*modelMetrics       `json:"by_model"`
	ByContributor map[string]*contributorMetrics `json:"by_contributor"`
}

func emptyMetrics() poolMetrics {
	return poolMetrics{contributionMetrics{Contributions: map[string]int64{}}, map[string]*modelMetrics{}, map[string]*contributorMetrics{}}
}

type metricsBucket struct {
	Start string `json:"start"`
	poolMetrics
}

type bucketUnit struct {
	format   string
	months   int
	duration time.Duration
}

var bucketUnits = map[string]bucketUnit{
	"hour":  {"%Y-%m-%dT%H:00:00Z", 0, time.Hour},
	"day":   {"%Y-%m-%dT00:00:00Z", 0, 24 * time.Hour},
	"month": {"%Y-%m-01T00:00:00Z", 1, 0},
}

func (u bucketUnit) floor(t time.Time) time.Time {
	t = t.UTC()
	if u.months != 0 {
		return time.Date(t.Year(), t.Month(), 1, 0, 0, 0, 0, time.UTC)
	}
	return t.Truncate(u.duration)
}

func (u bucketUnit) step(t time.Time, n int) time.Time {
	return t.AddDate(0, n*u.months, 0).Add(time.Duration(n) * u.duration)
}

// Aggregate in SQLite before assembling the public dimensions. Only the listed
// actions, display names and reported model IDs enter the public response.
func (s *Store) readMetrics(ctx context.Context, format, from, to string, buckets map[string]*poolMetrics) error {
	period := "''"
	where := ""
	var bounds []any
	if format != "" {
		period = "strftime('" + format + "',created)"
		where = " AND created>=? AND created<?"
		bounds = []any{from, to, from, to}
	}
	rows, err := s.db.QueryContext(ctx, `WITH counts AS (
		SELECT `+period+` AS period,actor,action,'' AS model,count(*) AS n,0 AS i,0 AS o FROM events
		WHERE action IN ('propose','proposal_revise','assess_proposal','proposal_decide','open_investigation','task','claim','thesis','experiment','candidate','review','upstream')`+where+`
		GROUP BY period,actor,action
		UNION ALL
		SELECT `+period+` AS period,actor,'report_usage',model,count(*),sum(input_tokens),sum(output_tokens)
		FROM usage_samples WHERE 1=1`+where+` GROUP BY period,actor,model
	) SELECT period,actor,users.name,action,model,n,i,o FROM counts JOIN users ON users.id=counts.actor`, bounds...)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var period, actor, name, action, model string
		var n, input, output int64
		if err := rows.Scan(&period, &actor, &name, &action, &model, &n, &input, &output); err != nil {
			return err
		}
		m := buckets[period]
		person := m.ByContributor[actor]
		if person == nil {
			person = &contributorMetrics{contributionMetrics{Contributions: map[string]int64{}}, name}
			m.ByContributor[actor] = person
		}
		if action != "report_usage" {
			m.Contributions[action] += n
			person.Contributions[action] += n
			continue
		}
		if model == "" {
			model = "(unreported)"
		}
		usage := m.ByModel[model]
		if usage == nil {
			usage = &modelMetrics{}
			m.ByModel[model] = usage
		}
		usage.Reports += n
		usage.Input += input
		usage.Output += output
		person.Input += input
		person.Output += output
		m.Input += input
		m.Output += output
	}
	return rows.Err()
}

func (s *Server) metricsHandler(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Access-Control-Allow-Origin", "*")
	if r.URL.Path == "/api/v1/metrics" {
		m := emptyMetrics()
		if err := s.store.readMetrics(r.Context(), "", "", "", map[string]*poolMetrics{"": &m}); err != nil {
			fail(w, err)
			return
		}
		w.Header().Set("Cache-Control", "public, max-age=60")
		writeJSON(w, 200, m)
		return
	}
	q := r.URL.Query()
	bucket := q.Get("bucket")
	if bucket == "" {
		bucket = "day"
	}
	unit, ok := bucketUnits[bucket]
	if !ok {
		fail(w, invalid("bucket must be hour, day or month"))
		return
	}
	bound := func(key string, fallback time.Time) (time.Time, error) {
		if !q.Has(key) {
			return fallback, nil
		}
		t, err := time.Parse(time.RFC3339, q.Get(key))
		if err != nil || !t.Equal(unit.floor(t)) {
			return time.Time{}, invalid(key + " must be an RFC3339 timestamp on a UTC bucket boundary")
		}
		return t.UTC(), nil
	}
	end, err := bound("to", unit.step(unit.floor(s.store.now()), 1))
	if err != nil {
		fail(w, err)
		return
	}
	start, err := bound("from", unit.step(end, -30))
	if err != nil {
		fail(w, err)
		return
	}
	if !start.Before(end) {
		fail(w, invalid("from must precede to"))
		return
	}
	series := []metricsBucket{}
	for t := start; t.Before(end); t = unit.step(t, 1) {
		if len(series) == 744 {
			fail(w, invalid("request at most 744 buckets"))
			return
		}
		series = append(series, metricsBucket{stamp(t), emptyMetrics()})
	}
	buckets := make(map[string]*poolMetrics, len(series))
	for i := range series {
		buckets[series[i].Start] = &series[i].poolMetrics
	}
	if err := s.store.readMetrics(r.Context(), unit.format, stamp(start), stamp(end), buckets); err != nil {
		fail(w, err)
		return
	}
	w.Header().Set("Cache-Control", "public, max-age=60")
	writeJSON(w, 200, map[string]any{"bucket": bucket, "from": stamp(start), "to": stamp(end), "buckets": series})
}
