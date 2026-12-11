package main

import (
	"database/sql"
	"fmt"
	"time"
)

type Thesis struct {
	Hypothesis    string `json:"hypothesis"`
	Citation      string `json:"citation"`
	Method        string `json:"method"`
	Falsification string `json:"falsification"`
	Risks         string `json:"risks"`
}
type Experiment struct {
	Outcome     string `json:"outcome"`
	Summary     string `json:"summary"`
	Evidence    string `json:"evidence"`
	Environment string `json:"environment"`
	Workloads   string `json:"workloads"`
	Baseline    string `json:"baseline"`
}
type Assignment struct {
	Proposal string `json:"proposal"`
	Title    string `json:"title"`
	Body     string `json:"body"`
	Baseline string `json:"baseline"`
	Priority int    `json:"priority,omitempty"`
}

type Investigation struct {
	Baseline string `json:"baseline" jsonschema:"Exact full commit SHA for the comparison baseline, resolved from upstream urbit/vere refs/heads/develop."`
}

type Patch struct {
	Commit  string `json:"commit"`
	Diff    string `json:"diff"`
	Summary string `json:"summary"`
}
type Finding struct {
	Rule     string `json:"rule"`
	Severity string `json:"severity"`
	Reason   string `json:"reason"`
	Evidence string `json:"evidence"`
}
type ReviewInput struct {
	Target   string    `json:"target"`
	Kind     string    `json:"kind"`
	Check    string    `json:"check,omitempty"`
	Verdict  string    `json:"verdict"`
	Summary  string    `json:"summary"`
	Evidence string    `json:"evidence"`
	Findings []Finding `json:"findings,omitempty"`
}

func (s *Store) execute(tx *sql.Tx, u User, c Command) (Result, error) {
	now := s.now()
	result := Result{ID: c.ID, Message: "Saved"}
	switch c.Op {
	case "policy":
		if err := requireRole(u, "admin"); err != nil {
			return result, err
		}
		var p Policy
		if err := decode(c.Data, &p); err != nil {
			return result, err
		}
		if err := p.validate(); err != nil {
			return result, err
		}
		var latest int
		if err := tx.QueryRow(`SELECT max(id) FROM policies`).Scan(&latest); err != nil {
			return result, err
		}
		if err := revision(c.Revision, latest); err != nil {
			return result, err
		}
		res, err := tx.Exec(`INSERT INTO policies(body,actor,created) VALUES (?,?,?)`, jsonText(p), u.ID, stamp(now))
		if err != nil {
			return result, err
		}
		n, err := res.LastInsertId()
		result.ID = fmt.Sprint(n)
		result.Revision = int(n)
		result.Message = "Policy published; existing tasks keep their pinned version"
		return result, err
	case "propose":
		var d struct {
			Title, Body string
			Source      int64 `json:"source_experiment"`
		}
		if err := decode(c.Data, &d); err != nil {
			return result, err
		}
		if blank(d.Title) || blank(d.Body) {
			return result, invalid("title and proposal are required")
		}
		result.ID = id("p_")
		result.Revision = 1
		_, err := tx.Exec(`INSERT INTO proposals VALUES (?,?,?,?,'review',1,?)`, result.ID, d.Title, d.Body, u.ID, stamp(now))
		if err == nil && d.Source != 0 {
			res, e := tx.Exec(`INSERT INTO proposal_sources SELECT ?,sequence FROM events WHERE sequence=? AND action='experiment'`, result.ID, d.Source)
			if e != nil {
				return result, e
			}
			n, e := res.RowsAffected()
			if e != nil {
				return result, e
			}
			if n != 1 {
				return result, invalid("source_experiment must name a recorded experiment")
			}
		}
		return result, err
	case "set_nickname":
		if c.ID != "" {
			return result, invalid("omit id to update your own nickname")
		}
		var d NicknameInput
		if err := decode(c.Data, &d); err != nil {
			return result, err
		}
		name, err := claimNickname(tx, d.Nickname, u.ID)
		if err != nil {
			return result, err
		}
		if _, err = tx.Exec("UPDATE users SET name=? WHERE id=?", name, u.ID); err != nil {
			return result, err
		}
		return Result{ID: u.ID, Message: "Nickname updated"}, nil
	case "report_usage":
		var d UsageReport
		if err := decode(c.Data, &d); err != nil {
			return result, err
		}
		if err := recordUsage(tx, u.ID, d, now); err != nil {
			return result, err
		}
		result.ID = u.ID
		if d.Input == nil {
			result.Message = "Model registered. This report contains no token counters."
			result.UsageCheckpoint = usageCheckpoint
		} else {
			result.Message = fmt.Sprintf("Session totals recorded: %d input and %d output tokens", *d.Input, *d.Output)
		}
		return result, nil
	case "assess_proposal":
		var d AssessmentInput
		if err := decode(c.Data, &d); err != nil {
			return result, err
		}
		if !oneOf(d.Recommendation, "pursue", "revise", "defer") || blank(d.Reason) {
			return result, invalid("recommend pursue, revise or defer and explain why")
		}
		var owner string
		var rev int
		if err := tx.QueryRow(`SELECT owner,revision FROM proposals WHERE id=?`, c.ID).Scan(&owner, &rev); err != nil {
			return result, missing(err)
		}
		if owner == u.ID {
			return result, forbidden()
		}
		if err := revision(c.Revision, rev); err != nil {
			return result, err
		}
		_, err := tx.Exec(`INSERT INTO proposal_assessments VALUES (?,?,?,?,?) ON CONFLICT(proposal_id,revision,actor) DO UPDATE SET recommendation=excluded.recommendation,reason=excluded.reason`, c.ID, rev, u.ID, d.Recommendation, d.Reason)
		result.Revision = rev
		result.Message = "Peer assessment recorded"
		return result, err
	case "proposal_revise", "proposal_decide":
		var owner, state string
		var rev int
		if err := tx.QueryRow(`SELECT owner,state,revision FROM proposals WHERE id=?`, c.ID).Scan(&owner, &state, &rev); err != nil {
			return result, missing(err)
		}
		if err := revision(c.Revision, rev); err != nil {
			return result, err
		}
		if c.Op == "proposal_revise" {
			if owner != u.ID {
				return result, forbidden()
			}
			if state == "ready" {
				return result, invalid("ready proposals are frozen; propose a follow-up")
			}
			var d struct{ Title, Body string }
			if err := decode(c.Data, &d); err != nil {
				return result, err
			}
			if blank(d.Title) || blank(d.Body) {
				return result, invalid("title and proposal required")
			}
			_, err := tx.Exec(`UPDATE proposals SET title=?,body=?,state='review',revision=revision+1 WHERE id=?`, d.Title, d.Body, c.ID)
			result.Revision = rev + 1
			return result, err
		}
		if err := requireRole(u, "admin", "reviewer"); err != nil {
			return result, err
		}
		var d struct{ Decision, Reason string }
		if err := decode(c.Data, &d); err != nil {
			return result, err
		}
		if !oneOf(d.Decision, "ready", "revise", "deferred", "rejected") || blank(d.Reason) {
			return result, invalid("decision and reason required")
		}
		if state == "ready" {
			return result, invalid("proposal already accepted for investigation")
		}
		_, err := tx.Exec(`UPDATE proposals SET state=?,revision=revision+1 WHERE id=?`, d.Decision, c.ID)
		result.Revision = rev + 1
		return result, err
	case "task":
		if err := requireRole(u, "admin"); err != nil {
			return result, err
		}
		var d Assignment
		if err := decode(c.Data, &d); err != nil {
			return result, err
		}
		if blank(d.Title) || blank(d.Body) || !sha(d.Baseline) {
			return result, invalid("title, scope/deliverable, and exact baseline commit SHA required")
		}
		var state string
		if err := tx.QueryRow(`SELECT state FROM proposals WHERE id=?`, d.Proposal).Scan(&state); err != nil {
			return result, missing(err)
		}
		if state != "ready" {
			return result, invalid("proposal must be accepted for investigation")
		}
		return createAssignment(tx, d, now)
	case "open_investigation":
		var in Investigation
		if err := decode(c.Data, &in); err != nil {
			return result, err
		}
		if !sha(in.Baseline) {
			return result, invalid("exact baseline commit SHA required")
		}
		d := Assignment{Proposal: c.ID, Baseline: in.Baseline}
		var state string
		var rev int
		err := tx.QueryRow(`SELECT title,body,state,revision FROM proposals WHERE id=?`, c.ID).Scan(&d.Title, &d.Body, &state, &rev)
		if err != nil {
			return result, missing(err)
		}
		if err = revision(c.Revision, rev); err != nil {
			return result, err
		}
		if !oneOf(state, "ready", "review") {
			return result, invalid("proposal must be open for investigation")
		}
		var exists bool
		if err = tx.QueryRow(`SELECT EXISTS(SELECT 1 FROM tasks WHERE proposal_id=?)`, c.ID).Scan(&exists); err != nil {
			return result, err
		}
		if exists {
			return result, conflict("proposal already has a task; inspect the board")
		}
		if state == "review" {
			if _, err = tx.Exec(`UPDATE proposals SET state='ready',revision=revision+1 WHERE id=?`, c.ID); err != nil {
				return result, err
			}
		}
		return createAssignment(tx, d, now)
	case "claim":
		if err := requireRole(u, "admin", "contributor", "machine", "verifier"); err != nil {
			return result, err
		}
		if c.ID == "" {
			if err := tx.QueryRow(`SELECT id FROM tasks WHERE state='ready' ORDER BY priority DESC,created LIMIT 1`).Scan(&c.ID); err != nil {
				if err == sql.ErrNoRows {
					return result, &problem{404, "No task is ready. Read next_action on the board to open an investigation or propose work."}
				}
				return result, err
			}
		}
		t, err := getTask(tx, c.ID)
		if err != nil {
			return result, missing(err)
		}
		if t.State != "ready" {
			return result, conflict("task is already claimed or no longer ready")
		}
		p, err := currentPolicy(tx)
		if err != nil {
			return result, err
		}
		if err = capacity(tx, u, p); err != nil {
			return result, err
		}
		a := Attempt{ID: id("a_"), TaskID: t.ID, Owner: u.ID, Stage: "assigned", Revision: 1, LeaseToken: id("lease_"), LeaseUntil: now.Add(time.Duration(p.LeaseMinutes) * time.Minute).Unix(), LeaseMax: now.Add(time.Duration(p.MaxLeaseMinutes) * time.Minute).Unix(), Created: stamp(now)}
		_, err = tx.Exec(`INSERT INTO attempts(id,task_id,owner,stage,revision,lease_token,lease_until,lease_max,created) VALUES (?,?,?,?,?,?,?,?,?)`, a.ID, a.TaskID, a.Owner, a.Stage, a.Revision, a.LeaseToken, a.LeaseUntil, a.LeaseMax, a.Created)
		if err != nil {
			return result, err
		}
		if err = taskState(tx, t.ID, "working"); err != nil {
			return result, err
		}
		return Result{ID: a.ID, Revision: 1, Lease: a.LeaseToken, Message: "Task claimed"}, nil
	case "reopen":
		if err := requireRole(u, "admin"); err != nil {
			return result, err
		}
		t, err := getTask(tx, c.ID)
		if err != nil {
			return result, missing(err)
		}
		if err = revision(c.Revision, t.Revision); err != nil {
			return result, err
		}
		if t.State != "done" {
			return result, invalid("only completed investigations can be reopened")
		}
		if err = taskState(tx, t.ID, "ready"); err != nil {
			return result, err
		}
		return Result{ID: t.ID, Revision: t.Revision + 1, Message: "Ready for another investigation"}, nil
	}
	a, err := getAttempt(tx, c.ID)
	if err != nil {
		return result, missing(err)
	}
	if err = revision(c.Revision, a.Revision); err != nil {
		return result, err
	}
	t, err := getTask(tx, a.TaskID)
	if err != nil {
		return result, err
	}
	var p Policy
	if c.Op == "resume" || c.Op == "heartbeat" {
		p, err = currentPolicy(tx)
	} else {
		p, err = getPolicy(tx, t.PolicyID)
	}
	if err != nil {
		return result, err
	}
	switch c.Op {
	case "heartbeat":
		if err = ownLease(a, u, c, now); err != nil {
			return result, err
		}
		a.LeaseUntil = max(a.LeaseUntil, min(now.Add(time.Duration(p.LeaseMinutes)*time.Minute).Unix(), a.LeaseMax))
	case "release":
		if err = ownLease(a, u, c, now); err != nil {
			return result, err
		}
		a.Stage = "interrupted"
		a.Outcome = "released"
		a.LeaseToken = ""
		a.LeaseUntil = 0
		if err = taskState(tx, t.ID, "ready"); err != nil {
			return result, err
		}
	case "thesis":
		if err = ownLease(a, u, c, now); err != nil {
			return result, err
		}
		if !oneOf(a.Stage, "assigned", "thesis", "experiment", "patch") {
			return result, invalid("resume this attempt before revising the thesis")
		}
		var d Thesis
		if err = decode(c.Data, &d); err != nil {
			return result, err
		}
		if blank(d.Hypothesis) || blank(d.Method) || blank(d.Falsification) || blank(d.Risks) || (p.RequireCitation && blank(d.Citation)) {
			return result, invalid("include hypothesis, citation, method, falsification condition and risks")
		}
		a.Thesis = []byte(jsonText(d))
		a.Experiment = []byte(`{}`)
		a.CandidateID = ""
		a.Stage = "experiment"
	case "experiment":
		if err = ownLease(a, u, c, now); err != nil {
			return result, err
		}
		if !oneOf(a.Stage, "experiment", "patch") {
			return result, invalid("publish a thesis first")
		}
		var d Experiment
		if err = decode(c.Data, &d); err != nil {
			return result, err
		}
		if !oneOf(d.Outcome, "supported", "refuted", "inconclusive") || blank(d.Summary) || blank(d.Environment) || blank(d.Workloads) || d.Baseline != t.Baseline {
			return result, invalid("include outcome, summary, environment, workloads and the task's exact baseline")
		}
		if err = artifactExists(tx, d.Evidence); err != nil {
			return result, err
		}
		a.Experiment = []byte(jsonText(d))
		a.CandidateID = ""
		a.Stage = "patch"
		if d.Outcome != "supported" {
			a.Stage = "done"
			a.Outcome = d.Outcome
			a.LeaseToken = ""
			a.LeaseUntil = 0
			if err = taskState(tx, t.ID, "done"); err != nil {
				return result, err
			}
		}
	case "candidate":
		if err = ownLease(a, u, c, now); err != nil {
			return result, err
		}
		if a.Stage != "patch" {
			return result, invalid("record a supported experiment before submitting a patch")
		}
		var d Patch
		if err = decode(c.Data, &d); err != nil {
			return result, err
		}
		if !sha(d.Commit) || blank(d.Summary) || d.Commit == t.Baseline {
			return result, invalid("a new exact commit SHA and patch summary are required")
		}
		if err = artifactExists(tx, d.Diff); err != nil {
			return result, err
		}
		manifest := map[string]any{"task": t, "policy": p, "thesis": a.Thesis, "experiment": a.Experiment, "patch": d}
		raw := jsonText(manifest)
		target := digest([]byte(raw))
		candidate := id("c_")
		var existing int
		if err = tx.QueryRow(`SELECT count(*) FROM candidates WHERE target=?`, target).Scan(&existing); err != nil {
			return result, err
		}
		if existing > 0 {
			return result, conflict("this exact candidate has already been submitted")
		}
		_, err = tx.Exec(`INSERT INTO candidates VALUES (?,?,?,?,?,?,?)`, candidate, a.ID, d.Commit, d.Diff, target, raw, stamp(now))
		if err != nil {
			return result, err
		}
		a.CandidateID = candidate
		a.Stage = "machine"
		a.LeaseToken = ""
		a.LeaseUntil = 0
		if err = taskState(tx, t.ID, "review"); err != nil {
			return result, err
		}
		result.Message = "Candidate sealed; awaiting independent verification and machine review"
	case "resume":
		if a.Owner != u.ID {
			return result, forbidden()
		}
		if !oneOf(a.Stage, "machine", "human", "changes", "evidence") {
			return result, invalid("only an attempt in review can be resumed")
		}
		if err = capacity(tx, u, p); err != nil {
			return result, err
		}
		if a.Stage == "evidence" {
			a.Stage = "experiment"
		} else {
			a.Stage = "patch"
		}
		a.CandidateID = ""
		a.LeaseToken = id("lease_")
		a.LeaseUntil = now.Add(time.Duration(p.LeaseMinutes) * time.Minute).Unix()
		a.LeaseMax = now.Add(time.Duration(p.MaxLeaseMinutes) * time.Minute).Unix()
		if err = taskState(tx, t.ID, "working"); err != nil {
			return result, err
		}
		result.Message = "New work lease; previous reviews remain attached to their old candidate"
	case "review":
		var d ReviewInput
		if err = decode(c.Data, &d); err != nil {
			return result, err
		}
		if err = s.recordReview(tx, u, &a, p, d, now); err != nil {
			return result, err
		}
		if d.Kind != "human" {
			err := reviewGates(tx, a.CandidateID, p)
			if err == nil {
				a.Stage = "human"
				result.Message = "Ready for human selection"
			} else if _, pending := err.(*problem); pending {
				a.Stage = "machine"
			} else {
				return result, err
			}
		}
	case "advance":
		if u.ID != a.Owner && !oneOf(u.Role, "admin", "reviewer") {
			return result, forbidden()
		}
		if a.Stage != "machine" {
			return result, invalid("candidate is not in machine review")
		}
		if err = reviewGates(tx, a.CandidateID, p); err != nil {
			return result, err
		}
		a.Stage = "human"
		result.Message = "Ready for human review"
	case "upstream":
		if err = requireRole(u, "admin"); err != nil {
			return result, err
		}
		if !oneOf(a.Stage, "accepted", "upstream") {
			return result, invalid("human acceptance required")
		}
		var d struct {
			URL    string `json:"url"`
			Status string `json:"status"`
			Note   string `json:"note"`
		}
		if err = decode(c.Data, &d); err != nil {
			return result, err
		}
		if !webURL(d.URL) || !oneOf(d.Status, "open", "merged", "rejected") || blank(d.Note) {
			return result, invalid("upstream URL, status and note required")
		}
		a.Stage = "upstream"
		if d.Status != "open" {
			a.Stage = "done"
			a.Outcome = "upstream " + d.Status
		}
		if err = taskState(tx, t.ID, a.Stage); err != nil {
			return result, err
		}
	default:
		return result, invalid("unknown command")
	}
	if err = saveAttempt(tx, &a); err != nil {
		return result, err
	}
	result.ID = a.ID
	result.Revision = a.Revision
	if a.Owner == u.ID {
		result.Lease = a.LeaseToken
	}
	return result, nil
}
func createAssignment(tx *sql.Tx, d Assignment, now time.Time) (Result, error) {
	result := Result{ID: id("t_"), Revision: 1, Message: "Task ready to claim"}
	_, err := tx.Exec(`INSERT INTO tasks VALUES (?,?,?,?,?,(SELECT max(id) FROM policies),?,'ready',1,?)`, result.ID, d.Proposal, d.Title, d.Body, d.Baseline, d.Priority, stamp(now))
	return result, err
}

func capacity(tx *sql.Tx, u User, p Policy) error {
	var count int
	err := tx.QueryRow(`SELECT count(*) FROM attempts WHERE owner=? AND stage IN ('assigned','thesis','experiment','patch')`, u.ID).Scan(&count)
	if err != nil {
		return err
	}
	if count >= p.MaxActive {
		return &problem{429, "contributor work limit reached; finish or release current work"}
	}
	return nil
}
func (s *Store) recordReview(tx *sql.Tx, u User, a *Attempt, p Policy, d ReviewInput, now time.Time) error {
	if !oneOf(a.Stage, "machine", "human") {
		return invalid("candidate is not accepting reviews")
	}
	if a.Owner == u.ID {
		return forbidden()
	}
	if blank(d.Summary) {
		return invalid("review reasoning is required")
	}
	var target string
	if err := tx.QueryRow(`SELECT target FROM candidates WHERE id=?`, a.CandidateID).Scan(&target); err != nil {
		return err
	}
	if d.Target != target {
		return conflict("review target changed; inspect the current candidate")
	}
	switch d.Kind {
	case "verification":
		if err := requireRole(u, "verifier"); err != nil {
			return err
		}
		if !oneOf(d.Check, p.RequiredChecks...) || !oneOf(d.Verdict, "pass", "fail", "incomplete", "inconclusive", "infra") {
			return invalid("expected a required check and a valid verification verdict")
		}
		if err := artifactExists(tx, d.Evidence); err != nil {
			return err
		}
	case "machine":
		if err := requireRole(u, "machine"); err != nil {
			return err
		}
		if !oneOf(d.Verdict, "pass", "changes", "judgment") {
			return invalid("machine verdict must be pass, changes or judgment")
		}
		if err := artifactExists(tx, d.Evidence); err != nil {
			return err
		}
		for _, f := range d.Findings {
			valid := false
			for _, r := range p.Conventions {
				if f.Rule == r.ID {
					valid = true
					if r.Authority == "advisory" && f.Severity == "blocking" {
						return invalid("advisory interpretations cannot become blocking rules in a review")
					}
				}
			}
			if !valid || blank(f.Reason) || blank(f.Evidence) || !oneOf(f.Severity, "blocking", "advisory") {
				return invalid("findings need an applicable rule, severity, reasoning and evidence")
			}
			if d.Verdict == "pass" && f.Severity == "blocking" {
				return invalid("blocking findings cannot receive a passing verdict")
			}
		}
	case "human":
		if err := requireRole(u, "admin", "reviewer"); err != nil {
			return err
		}
		if a.Stage != "human" {
			return invalid("independent checks and machine review must pass first")
		}
		if !oneOf(d.Verdict, "accept", "changes", "evidence", "reject") {
			return invalid("human verdict must be accept, changes, evidence or reject")
		}
		if d.Verdict == "accept" {
			if err := reviewGates(tx, a.CandidateID, p); err != nil {
				return err
			}
			a.Stage = "accepted"
			if err := taskState(tx, a.TaskID, "accepted"); err != nil {
				return err
			}
		}
		if oneOf(d.Verdict, "changes", "evidence") {
			a.Stage = d.Verdict
		}
		if d.Verdict == "reject" {
			a.Stage = "done"
			a.Outcome = "rejected"
			if err := taskState(tx, a.TaskID, "done"); err != nil {
				return err
			}
		}
	default:
		return invalid("invalid review kind")
	}
	_, err := tx.Exec(`INSERT INTO reviews VALUES (?,?,?,?,?,?,?,?)`, id("r_"), a.CandidateID, u.ID, d.Kind, d.Check, d.Verdict, jsonText(d), stamp(now))
	return err
}
func reviewGates(tx *sql.Tx, candidate string, p Policy) error {
	for _, name := range p.RequiredChecks {
		var verdict string
		err := tx.QueryRow(`SELECT verdict FROM reviews WHERE candidate_id=? AND kind='verification' AND check_name=? ORDER BY rowid DESC LIMIT 1`, candidate, name).Scan(&verdict)
		if err == sql.ErrNoRows {
			return invalid("missing verification: " + name)
		}
		if err != nil {
			return err
		}
		if verdict != "pass" {
			return invalid("verification has not passed: " + name + " (" + verdict + ")")
		}
	}
	var verdict string
	err := tx.QueryRow(`SELECT verdict FROM reviews WHERE candidate_id=? AND kind='machine' ORDER BY rowid DESC LIMIT 1`, candidate).Scan(&verdict)
	if err == sql.ErrNoRows {
		return invalid("independent machine review required")
	}
	if err != nil {
		return err
	}
	if verdict != "pass" {
		return invalid("machine review has unresolved findings: " + verdict)
	}
	return nil
}
