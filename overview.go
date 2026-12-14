package main

import (
	"context"
	"encoding/json"
	"strconv"
)

type publicTask struct {
	ID, Title, Contributor, ContributorID, Stage string
}

type publicQueue struct {
	Name, Empty string
	Count       int
	Tasks       []publicTask
}

type publicUpdate struct {
	Title, Actor, ActorID, Action, Detail, Created, Path string
	Sequence                                             int64
}

type publicOverview struct {
	Order           ranking
	Columns         []rankColumn
	Leaders         []contributorStats
	MeteredSessions int
	Usage           TokenCounts
	Queues          []publicQueue
	Updates         []publicUpdate
}

func (s *Store) overview(ctx context.Context, order ranking) (publicOverview, error) {
	view := publicOverview{Order: order, Columns: rankColumns, Queues: []publicQueue{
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
		SELECT t.title,t.priority,t.created,t.id,coalesce(u.name,'') AS owner, coalesce(u.id,'') AS owner_id,coalesce(a.stage,'') AS stage,
		CASE WHEN t.state='working' AND a.lease_until<=? THEN 'ready' WHEN a.stage='human' THEN 'selection' ELSE t.state END AS phase
		FROM tasks t LEFT JOIN attempts a ON a.task_id=t.id AND a.stage NOT IN ('done','interrupted')
		LEFT JOIN users u ON u.id=a.owner WHERE t.state IN ('ready','working','review')
	), ranked AS (
		SELECT *,count(*) OVER (PARTITION BY phase) AS total,
		row_number() OVER (PARTITION BY phase ORDER BY priority DESC,created DESC,id) AS position FROM work
	) SELECT phase,total,id,title,owner,owner_id,stage FROM ranked WHERE position<=6 ORDER BY phase,position`, s.now().Unix())
	if err != nil {
		return view, err
	}
	for rows.Next() {
		var phase string
		var total int
		var t publicTask
		if err := rows.Scan(&phase, &total, &t.ID, &t.Title, &t.Contributor, &t.ContributorID, &t.Stage); err != nil {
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

	view.Leaders, err = s.leaderboard(ctx, order)
	if err != nil {
		return view, err
	}
	view.Updates, err = s.publicUpdates(ctx, "", 0, 6)
	return view, err
}

func (s *Store) publicUpdates(ctx context.Context, actor string, before int64, limit int) ([]publicUpdate, error) {
	query := `SELECT coalesce(t.title,p.title,''),u.name,u.id,e.action,
		CASE WHEN e.action IN ('experiment','review','upstream') THEN e.body ELSE '{}' END,e.created,e.sequence,coalesce(t.id,''),coalesce(p.id,'')
		FROM events e JOIN users u ON u.id=e.actor
		LEFT JOIN attempts a ON a.id=e.entity
		LEFT JOIN tasks t ON t.id=coalesce(a.task_id,e.entity)
		LEFT JOIN proposals p ON p.id=e.entity
		WHERE e.action IN ('propose','proposal_revise','proposal_decide','task','open_investigation','assess_proposal','claim','release','expired','resume','reopen','advance','thesis','experiment','candidate','review','upstream')`
	var args []any
	if actor != "" {
		query += " AND e.actor=?"
		args = append(args, actor)
	}
	if before > 0 {
		query += " AND e.sequence<?"
		args = append(args, before)
	}
	rows, err := s.db.QueryContext(ctx, query+" ORDER BY e.sequence DESC LIMIT ?", append(args, limit)...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var updates []publicUpdate
	labels := map[string]string{"propose": "Proposed", "proposal_revise": "Revised proposal", "proposal_decide": "Decided proposal", "task": "Opened assignment", "open_investigation": "Opened investigation", "assess_proposal": "Assessed proposal", "claim": "Claimed", "release": "Released", "resume": "Resumed work", "expired": "Lease expired", "reopen": "Reopened assignment", "advance": "Requested human review", "thesis": "Published hypothesis", "experiment": "Reported experiment", "candidate": "Submitted patch", "review": "Reviewed patch", "upstream": "Updated upstream PR"}
	for rows.Next() {
		var update publicUpdate
		var body []byte
		var task, proposal string
		if err := rows.Scan(&update.Title, &update.Actor, &update.ActorID, &update.Action, &body, &update.Created, &update.Sequence, &task, &proposal); err != nil {
			return nil, err
		}
		var report struct {
			Data struct{ Outcome, Verdict, Kind, Status string }
		}
		if err := json.Unmarshal(body, &report); err != nil {
			return nil, err
		}
		if task != "" {
			update.Path = "/tasks/" + task
		} else if proposal != "" {
			update.Path = "/#proposal/" + proposal
		}
		switch update.Action {
		case "experiment":
			update.Path = "/#research/" + strconv.FormatInt(update.Sequence, 10)
			update.Detail = report.Data.Outcome
		case "review":
			update.Path = "/#task/" + task
			update.Detail = report.Data.Kind + " · " + report.Data.Verdict
		case "upstream":
			update.Detail = report.Data.Status
		}
		update.Action = labels[update.Action]
		updates = append(updates, update)
	}
	return updates, rows.Err()
}

// Public reads reflect expired work without changing leases. Keep event payloads,
// agent evidence, and sealed manifests in the authenticated workspace.
func (st *State) publicView(now int64) {
	expired := make(map[string]bool)
	for i := range st.Attempts {
		a := &st.Attempts[i]
		if oneOf(a.Stage, "assigned", "thesis", "experiment", "patch") && a.LeaseUntil <= now {
			expired[a.TaskID] = true
			a.Stage = "interrupted"
		}
		a.LeaseToken, a.LeaseUntil, a.LeaseMax = "", 0, 0
		var experiment Experiment
		if json.Unmarshal(a.Experiment, &experiment) == nil {
			experiment.Evidence = ""
			a.Experiment = json.RawMessage(jsonText(experiment))
		} else {
			a.Experiment = nil
		}
	}
	for i := range st.Tasks {
		t := &st.Tasks[i]
		if expired[t.ID] && t.State == "working" {
			t.State = "ready"
		}
	}
	for i := range st.Events {
		st.Events[i].Body = nil
		st.Events[i].Entity = ""
	}
	for i := range st.Candidates {
		c := &st.Candidates[i]
		c.Manifest, c.DiffHash, c.Target = nil, "", ""
	}
	for i := range st.Reviews {
		r := &st.Reviews[i]
		var report struct {
			Summary string `json:"summary"`
		}
		if json.Unmarshal(r.Body, &report) == nil {
			r.Body = json.RawMessage(jsonText(report))
		} else {
			r.Body = json.RawMessage("{}")
		}
	}
}
