package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"net/http"
	"strconv"
	"strings"
)

// A publication is an experiment command paired with its thesis at submission.
type Publication struct {
	ID         int64      `json:"id"`
	Task       string     `json:"task"`
	Title      string     `json:"title"`
	Attempt    string     `json:"attempt"`
	AuthorID   string     `json:"author_id"`
	Author     string     `json:"author"`
	Created    string     `json:"created"`
	Thesis     Thesis     `json:"thesis"`
	Experiment Experiment `json:"experiment"`
}

type researchPage struct {
	Results []Publication `json:"results"`
	Next    int64         `json:"next_before,omitempty"`
}

func (s *Store) research(ctx context.Context, id, before int64, query, outcome string) (researchPage, error) {
	page := researchPage{Results: []Publication{}}
	stmt := `SELECT e.sequence,t.id,t.title,e.entity,u.id,u.name,e.created,
	json_extract(h.body,'$.data'),json_extract(e.body,'$.data')
	FROM events e JOIN attempts a ON a.id=e.entity JOIN tasks t ON t.id=a.task_id
	JOIN users u ON u.id=e.actor JOIN events h ON h.sequence=(
	SELECT sequence FROM events WHERE entity=e.entity AND action='thesis'
	AND sequence<e.sequence ORDER BY sequence DESC LIMIT 1)
	WHERE e.action='experiment'`
	var args []any
	if id != 0 {
		stmt += " AND e.sequence=?"
		args = append(args, id)
	}
	if before != 0 {
		stmt += " AND e.sequence<?"
		args = append(args, before)
	}
	rows, err := s.db.QueryContext(ctx, stmt+" ORDER BY e.sequence DESC", args...)
	if err != nil {
		return page, err
	}
	defer rows.Close()
	query = strings.ToLower(strings.TrimSpace(query))
	for rows.Next() {
		var p Publication
		var thesis, experiment []byte
		if err := rows.Scan(&p.ID, &p.Task, &p.Title, &p.Attempt, &p.AuthorID, &p.Author, &p.Created, &thesis, &experiment); err != nil {
			return page, err
		}
		if err := json.Unmarshal(thesis, &p.Thesis); err != nil {
			return page, err
		}
		if err := json.Unmarshal(experiment, &p.Experiment); err != nil {
			return page, err
		}
		if outcome != "" && p.Experiment.Outcome != outcome {
			continue
		}
		if query != "" {
			fields := []string{p.Task, p.Title, p.Author, p.Thesis.Hypothesis, p.Thesis.Citation, p.Thesis.Method, p.Thesis.Risks, p.Thesis.Falsification, p.Experiment.Summary, p.Experiment.Environment, p.Experiment.Workloads, p.Experiment.Baseline}
			if !strings.Contains(strings.ToLower(strings.Join(fields, "\n")), query) {
				continue
			}
		}
		if len(page.Results) == 50 {
			page.Next = page.Results[49].ID
			break
		}
		page.Results = append(page.Results, p)
	}
	return page, rows.Err()
}

func (s *Server) researchHandler(w http.ResponseWriter, r *http.Request) {
	if _, err := s.user(r); err != nil {
		fail(w, err)
		return
	}
	s.serveResearch(w, r, false)
}

func (s *Server) publicResearch(w http.ResponseWriter, r *http.Request) {
	s.serveResearch(w, r, true)
}

func (s *Server) serveResearch(w http.ResponseWriter, r *http.Request, public bool) {
	params := r.URL.Query()
	var id, before int64
	var err error
	if raw := r.PathValue("id"); raw != "" {
		id, err = strconv.ParseInt(raw, 10, 64)
		if err != nil || id < 1 {
			fail(w, invalid("invalid experiment ID"))
			return
		}
	}
	if raw := params.Get("before"); raw != "" {
		before, err = strconv.ParseInt(raw, 10, 64)
		if err != nil || before < 1 {
			fail(w, invalid("invalid pagination cursor"))
			return
		}
	}
	outcome := params.Get("outcome")
	if outcome != "" && !oneOf(outcome, "supported", "refuted", "inconclusive") {
		fail(w, invalid("unknown experiment outcome"))
		return
	}
	if id != 0 {
		before = 0
		outcome = ""
		params.Del("q")
	}
	page, err := s.store.research(r.Context(), id, before, params.Get("q"), outcome)
	if err != nil {
		fail(w, err)
		return
	}
	if public {
		for i := range page.Results {
			page.Results[i].Experiment.Evidence = ""
		}
	}
	if id != 0 {
		if len(page.Results) == 0 {
			fail(w, sql.ErrNoRows)
			return
		}
		writeJSON(w, 200, page.Results[0])
		return
	}
	writeJSON(w, 200, page)
}
