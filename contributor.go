package main

import (
	"context"
	"html/template"
	"log"
	"net/http"
	"strconv"
)

type contributorStats struct {
	User
	Proposals, ClaimedProposals, Experiments, Candidates, Accepted, Reviews int
	TokenCounts
	MeteredSessions int
}

type contributorProfile struct {
	contributorStats
	Models  []string
	Updates []publicUpdate
	Next    int64
}

const contributorStatsQuery = `SELECT u.id,u.name,u.role,coalesce(w.proposals,0),coalesce(cl.claimed,0),coalesce(w.experiments,0),coalesce(w.candidates,0),coalesce(w.reviews,0),coalesce(h.accepted,0),coalesce(m.i,0),coalesce(m.o,0),coalesce(m.sessions,0)
	FROM users u LEFT JOIN (
		SELECT actor,count(*) FILTER(WHERE action='propose') proposals,count(*) FILTER(WHERE action='experiment') experiments,
		count(*) FILTER(WHERE action='candidate') candidates,count(*) FILTER(WHERE action='review') reviews FROM events
		WHERE action IN ('propose','experiment','candidate','review') GROUP BY actor
	) w ON w.actor=u.id LEFT JOIN (
		SELECT p.owner,count(DISTINCT p.id) claimed FROM attempts a
		JOIN tasks t ON t.id=a.task_id JOIN proposals p ON p.id=t.proposal_id GROUP BY p.owner
	) cl ON cl.owner=u.id LEFT JOIN (
		SELECT a.owner,count(DISTINCT c.id) accepted FROM candidates c JOIN attempts a ON a.id=c.attempt_id
		JOIN reviews r ON r.candidate_id=c.id WHERE r.kind='human' AND r.verdict='accept' GROUP BY a.owner
	) h ON h.owner=u.id LEFT JOIN (
		SELECT actor,sum(input_tokens) i,sum(output_tokens) o,count(*) sessions FROM token_usage GROUP BY actor
	) m ON m.actor=u.id WHERE u.id!='system'`

func (p *contributorStats) scan(row interface{ Scan(...any) error }) error {
	return row.Scan(&p.ID, &p.Name, &p.Role, &p.Proposals, &p.ClaimedProposals, &p.Experiments, &p.Candidates, &p.Reviews, &p.Accepted, &p.Input, &p.Output, &p.MeteredSessions)
}

func (p contributorStats) Tokens() int64 { return p.Input + p.Output }

type rankColumn struct{ Key, Label, expression string }

var rankColumns = []rankColumn{
	{"name", "Contributor", "u.name COLLATE NOCASE"},
	{"submitted", "Submitted", "coalesce(w.candidates,0)"},
	{"accepted", "Accepted", "coalesce(h.accepted,0)"},
	{"claimed", "Claimed proposals", "coalesce(cl.claimed,0)"},
	{"experiments", "Experiments", "coalesce(w.experiments,0)"},
	{"reviews", "Reviews", "coalesce(w.reviews,0)"},
	{"tokens", "Tokens", "m.i+m.o"},
}

type ranking struct {
	Column    rankColumn
	Direction string
}

func rankBy(key, dir string) ranking {
	column := rankColumns[2]
	for _, c := range rankColumns {
		if c.Key == key {
			column = c
			break
		}
	}
	if dir != "asc" && dir != "desc" {
		dir = "desc"
		if column.Key == "name" {
			dir = "asc"
		}
	}
	return ranking{column, dir}
}

func (r ranking) Next(c rankColumn) string {
	if r.Column.Key == c.Key {
		if r.Direction == "asc" {
			return "desc"
		}
		return "asc"
	}
	return rankBy(c.Key, "").Direction
}

func (s *Store) leaderboard(ctx context.Context, order ranking) ([]contributorStats, error) {
	query := contributorStatsQuery + " AND (w.actor IS NOT NULL OR m.actor IS NOT NULL) ORDER BY " + order.Column.expression + " " + order.Direction + " NULLS LAST, coalesce(h.accepted,0) DESC,coalesce(w.candidates,0) DESC,coalesce(w.experiments,0) DESC,u.name,u.id LIMIT 5"
	rows, err := s.db.QueryContext(ctx, query)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var leaders []contributorStats
	for rows.Next() {
		var person contributorStats
		if err := person.scan(rows); err != nil {
			return nil, err
		}
		leaders = append(leaders, person)
	}
	return leaders, rows.Err()
}

func (s *Store) contributorProfile(ctx context.Context, id string, before int64) (contributorProfile, error) {
	var p contributorProfile
	err := p.scan(s.db.QueryRowContext(ctx, contributorStatsQuery+" AND u.id=?", id))
	if err != nil {
		return p, err
	}
	rows, err := s.db.QueryContext(ctx, `SELECT DISTINCT model FROM usage_session_models WHERE actor=? ORDER BY model`, id)
	if err != nil {
		return p, err
	}
	defer rows.Close()
	for rows.Next() {
		var model string
		if err := rows.Scan(&model); err != nil {
			return p, err
		}
		p.Models = append(p.Models, model)
	}
	if err := rows.Err(); err != nil {
		return p, err
	}
	const pageSize = 30
	p.Updates, err = s.publicUpdates(ctx, id, before, pageSize+1)
	if len(p.Updates) > pageSize {
		p.Updates = p.Updates[:pageSize]
		p.Next = p.Updates[pageSize-1].Sequence
	}
	return p, err
}

func (s *Server) contributorHandler(tmpl *template.Template) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var before int64
		if raw := r.URL.Query().Get("before"); raw != "" {
			var err error
			before, err = strconv.ParseInt(raw, 10, 64)
			if err != nil || before < 1 {
				fail(w, invalid("invalid history cursor"))
				return
			}
		}
		p, err := s.store.contributorProfile(r.Context(), r.PathValue("id"), before)
		if err != nil {
			fail(w, err)
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		if err := tmpl.ExecuteTemplate(w, "contributor.html", p); err != nil {
			log.Print(err)
		}
	}
}
