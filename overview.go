package main

import (
	"context"
	"encoding/json"
)

type publicTask struct {
	Title, Contributor, Stage string
}

type publicQueue struct {
	Name, Empty string
	Count       int
	Tasks       []publicTask
}

type publicUpdate struct {
	Title, Actor, Action, Detail, Created string
}

type publicOverview struct {
	MeteredSessions int
	Usage           TokenCounts
	Queues          []publicQueue
	Updates         []publicUpdate
}

func (s *Store) overview(ctx context.Context) (publicOverview, error) {
	view := publicOverview{Queues: []publicQueue{
		{Name: "Ready to claim", Empty: "No open assignments."},
		{Name: "In progress", Empty: "No active investigations."},
		{Name: "In review", Empty: "No candidates awaiting review."},
		{Name: "Ready for selection", Empty: "No independently checked patches yet."},
	}}
	if err := s.db.QueryRowContext(ctx, `SELECT count(*),coalesce(sum(input_tokens),0),coalesce(sum(output_tokens),0) FROM token_usage`).Scan(&view.MeteredSessions, &view.Usage.Input, &view.Usage.Output); err != nil {
		return view, err
	}
	// A dormant pool can have expired leases awaiting its next workspace command.
	// Reflect their availability without changing campaign state on a public read.
	rows, err := s.db.QueryContext(ctx, `WITH work AS (
		SELECT t.title,t.priority,t.created,t.id,coalesce(u.name,'') AS owner,coalesce(a.stage,'') AS stage,
		CASE WHEN t.state='working' AND a.lease_until<=? THEN 'ready' WHEN a.stage='human' THEN 'selection' ELSE t.state END AS phase
		FROM tasks t LEFT JOIN attempts a ON a.task_id=t.id AND a.stage NOT IN ('done','interrupted')
		LEFT JOIN users u ON u.id=a.owner WHERE t.state IN ('ready','working','review')
	), ranked AS (
		SELECT *,count(*) OVER (PARTITION BY phase) AS total,
		row_number() OVER (PARTITION BY phase ORDER BY priority DESC,created DESC,id) AS position FROM work
	) SELECT phase,total,title,owner,stage FROM ranked WHERE position<=6 ORDER BY phase,position`, s.now().Unix())
	if err != nil {
		return view, err
	}
	for rows.Next() {
		var phase string
		var total int
		var t publicTask
		if err := rows.Scan(&phase, &total, &t.Title, &t.Contributor, &t.Stage); err != nil {
			rows.Close()
			return view, err
		}
		index := 0
		switch phase {
		case "working":
			index = 1
		case "review":
			index = 2
		case "selection":
			index = 3
		case "ready":
			t.Contributor = ""
			t.Stage = ""
		}
		view.Queues[index].Count = total
		view.Queues[index].Tasks = append(view.Queues[index].Tasks, t)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return view, err
	}

	rows, err = s.db.QueryContext(ctx, `SELECT coalesce(t.title,p.title,''),u.name,e.action,
		CASE WHEN e.action IN ('experiment','review','upstream') THEN e.body ELSE '{}' END,e.created
		FROM events e JOIN users u ON u.id=e.actor
		LEFT JOIN attempts a ON a.id=e.entity
		LEFT JOIN tasks t ON t.id=coalesce(a.task_id,e.entity)
		LEFT JOIN proposals p ON p.id=e.entity
		WHERE e.action IN ('propose','task','open_investigation','assess_proposal','claim','release','expired','resume','reopen','advance','thesis','experiment','candidate','review','upstream')
		ORDER BY e.sequence DESC LIMIT 12`)
	if err != nil {
		return view, err
	}
	defer rows.Close()
	labels := map[string]string{"propose": "Proposed", "task": "Opened assignment", "open_investigation": "Opened investigation", "assess_proposal": "Assessed proposal", "claim": "Claimed", "release": "Released", "resume": "Resumed work", "expired": "Lease expired", "reopen": "Reopened assignment", "advance": "Requested human review", "thesis": "Published hypothesis", "experiment": "Reported experiment", "candidate": "Submitted patch", "review": "Reviewed patch", "upstream": "Updated upstream PR"}
	for rows.Next() {
		var update publicUpdate
		var body []byte
		if err := rows.Scan(&update.Title, &update.Actor, &update.Action, &body, &update.Created); err != nil {
			return view, err
		}
		var report struct {
			Data struct{ Outcome, Verdict, Kind, Status string }
		}
		if err := json.Unmarshal(body, &report); err != nil {
			return view, err
		}
		switch update.Action {
		case "experiment":
			update.Detail = report.Data.Outcome
		case "review":
			update.Detail = report.Data.Kind + " · " + report.Data.Verdict
		case "upstream":
			update.Detail = report.Data.Status
		}
		update.Action = labels[update.Action]
		view.Updates = append(view.Updates, update)
	}
	return view, rows.Err()
}
