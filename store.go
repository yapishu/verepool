package main

import (
	"context"
	"database/sql"
	_ "embed"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	_ "github.com/mattn/go-sqlite3"
)

//go:embed schema.sql
var schema string

type Store struct {
	db  *sql.DB
	now func() time.Time
}

func openStore(path string) (*Store, error) {
	abs, err := filepath.Abs(path)
	if err != nil {
		return nil, err
	}
	if err = os.MkdirAll(filepath.Dir(abs), 0700); err != nil {
		return nil, err
	}
	// Pre-create with private permissions; SQLite inherits these for WAL files.
	f, err := os.OpenFile(abs, os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return nil, err
	}
	f.Close()
	u := url.URL{Scheme: "file", Path: abs}
	db, err := sql.Open("sqlite3", u.String()+"?_foreign_keys=on&_journal_mode=WAL&_busy_timeout=5000&_txlock=immediate&_synchronous=FULL")
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(4)
	if _, err = db.Exec(schema); err != nil {
		db.Close()
		return nil, err
	}
	if err = migrateUsageHistory(db); err != nil {
		db.Close()
		return nil, err
	}
	if err = migrateBotNames(db); err != nil {
		db.Close()
		return nil, err
	}
	return &Store{db: db, now: time.Now}, nil
}
func (s *Store) init() error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	_, err = tx.Exec(`INSERT OR IGNORE INTO users VALUES ('system','System','admin')`)
	if err != nil {
		return err
	}
	_, err = tx.Exec(`INSERT INTO policies(body,actor,created) SELECT ?,'system',? WHERE NOT EXISTS(SELECT 1 FROM policies)`, jsonText(defaultPolicy()), stamp(s.now()))
	if err != nil {
		return err
	}
	return tx.Commit()
}
func (s *Store) addUser(name, role string) (User, string, error) {
	token := id("vp_")
	u, err := s.issueCredential(name, role, token, false)
	if err != nil {
		return User{}, "", err
	}
	return u, token, nil
}

func (s *Store) issueCredential(name, role, token string, allowExisting bool) (User, error) {
	if blank(name) || !oneOf(role, "admin", "contributor", "reviewer", "verifier", "machine") {
		return User{}, invalid("name and valid role required")
	}
	tx, err := s.db.Begin()
	if err != nil {
		return User{}, err
	}
	defer tx.Rollback()
	u := User{ID: id("u_"), Name: name, Role: role}
	res, err := tx.Exec(`INSERT INTO users VALUES (?,?,?) ON CONFLICT(name) DO NOTHING`, u.ID, u.Name, u.Role)
	if err != nil {
		return User{}, err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return User{}, err
	}
	if n == 0 {
		if !allowExisting {
			return User{}, conflict("that identity name is in use")
		}
		err = tx.QueryRow(`SELECT id,role FROM users WHERE name=?`, name).Scan(&u.ID, &u.Role)
		if err != nil {
			return User{}, err
		}
		if u.ID == "system" || strings.HasPrefix(u.ID, "dev_") {
			return User{}, conflict("that name belongs to a built-in identity")
		}
		if u.Role != role {
			return User{}, conflict("existing identity has role " + u.Role)
		}
	}
	_, err = tx.Exec(`INSERT INTO credentials(hash,user_id) VALUES (?,?)`, digest([]byte(token)), u.ID)
	if err != nil {
		return User{}, err
	}
	return u, tx.Commit()
}
func (s *Store) devUsers() error {
	for _, r := range []string{"admin", "contributor", "reviewer", "verifier", "machine"} {
		if _, err := s.db.Exec(`INSERT OR IGNORE INTO users VALUES (?,?,?)`, "dev_"+r, r, r); err != nil {
			return err
		}
	}
	return nil
}
func (s *Store) authenticate(token string) (User, error) {
	var u User
	err := s.db.QueryRow(`SELECT u.id,u.name,u.role FROM users u JOIN credentials c ON u.id=c.user_id WHERE c.hash=? AND c.revoked=0`, digest([]byte(token))).Scan(&u.ID, &u.Name, &u.Role)
	return u, err
}
func audit(tx *sql.Tx, u User, entity, action string, body any, t time.Time) error {
	_, err := tx.Exec(`INSERT INTO events(actor,entity,action,body,created) VALUES (?,?,?,?,?)`, u.ID, entity, action, jsonText(body), stamp(t))
	return err
}
func getPolicy(tx *sql.Tx, n int) (Policy, error) {
	return readPolicy(tx.QueryRow(`SELECT body FROM policies WHERE id=?`, n))
}
func currentPolicy(tx *sql.Tx) (Policy, error) {
	return readPolicy(tx.QueryRow(`SELECT body FROM policies ORDER BY id DESC LIMIT 1`))
}
func readPolicy(row *sql.Row) (Policy, error) {
	var raw string
	var p Policy
	err := row.Scan(&raw)
	if err != nil {
		return p, err
	}
	err = decode([]byte(raw), &p)
	return p, err
}
func getTask(tx *sql.Tx, n string) (Task, error) {
	var t Task
	err := tx.QueryRow(`SELECT id,proposal_id,title,body,baseline,policy_id,priority,state,revision,created FROM tasks WHERE id=?`, n).Scan(&t.ID, &t.ProposalID, &t.Title, &t.Body, &t.Baseline, &t.PolicyID, &t.Priority, &t.State, &t.Revision, &t.Created)
	return t, err
}
func getAttempt(tx *sql.Tx, n string) (Attempt, error) {
	var a Attempt
	var thesis, experiment string
	err := tx.QueryRow(`SELECT id,task_id,owner,stage,outcome,revision,lease_token,lease_until,lease_max,thesis,experiment,candidate_id,created FROM attempts WHERE id=?`, n).Scan(&a.ID, &a.TaskID, &a.Owner, &a.Stage, &a.Outcome, &a.Revision, &a.LeaseToken, &a.LeaseUntil, &a.LeaseMax, &thesis, &experiment, &a.CandidateID, &a.Created)
	a.Thesis = []byte(thesis)
	a.Experiment = []byte(experiment)
	return a, err
}
func saveAttempt(tx *sql.Tx, a *Attempt) error {
	a.Revision++
	_, err := tx.Exec(`UPDATE attempts SET stage=?,outcome=?,revision=?,lease_token=?,lease_until=?,lease_max=?,thesis=?,experiment=?,candidate_id=? WHERE id=?`, a.Stage, a.Outcome, a.Revision, a.LeaseToken, a.LeaseUntil, a.LeaseMax, string(a.Thesis), string(a.Experiment), a.CandidateID, a.ID)
	return err
}
func taskState(tx *sql.Tx, task, state string) error {
	_, err := tx.Exec(`UPDATE tasks SET state=?,revision=revision+1 WHERE id=?`, state, task)
	return err
}
func revision(got, want int) error {
	if got != want {
		return conflict("record changed; refresh before trying again")
	}
	return nil
}
func ownLease(a Attempt, u User, c Command, now time.Time) error {
	if a.Owner != u.ID {
		return forbidden()
	}
	if a.LeaseUntil <= now.Unix() || a.LeaseToken == "" || a.LeaseToken != c.Lease {
		return &problem{410, "lease ended or was replaced; claim or resume the work"}
	}
	return nil
}
func (s *Store) expire(tx *sql.Tx) error {
	rows, err := tx.Query(`SELECT id,task_id FROM attempts WHERE stage IN ('assigned','thesis','experiment','patch') AND lease_until<=?`, s.now().Unix())
	if err != nil {
		return err
	}
	var expired [][2]string
	for rows.Next() {
		var pair [2]string
		if err = rows.Scan(&pair[0], &pair[1]); err != nil {
			rows.Close()
			return err
		}
		expired = append(expired, pair)
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return err
	}
	for _, pair := range expired {
		_, err = tx.Exec(`UPDATE attempts SET stage='interrupted',outcome='lease expired',lease_token='',revision=revision+1 WHERE id=?`, pair[0])
		if err != nil {
			return err
		}
		if err = taskState(tx, pair[1], "ready"); err != nil {
			return err
		}
		if err = audit(tx, User{ID: "system"}, pair[0], "expired", map[string]string{"task_id": pair[1]}, s.now()); err != nil {
			return err
		}
	}
	return nil
}
func (s *Store) command(ctx context.Context, u User, key string, c Command) (Result, error) {
	if len(key) < 8 || len(key) > 128 {
		return Result{}, invalid("Idempotency-Key must be 8–128 characters")
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return Result{}, err
	}
	defer tx.Rollback()
	// Recheck credential ownership/role within the serialized domain transaction.
	var role string
	err = tx.QueryRow(`SELECT role FROM users WHERE id=?`, u.ID).Scan(&role)
	if err != nil || role != u.Role {
		return Result{}, forbidden()
	}
	h := digest([]byte(jsonText(c)))
	var oldHash, response string
	err = tx.QueryRow(`SELECT request_hash,response FROM commands WHERE actor=? AND key=?`, u.ID, key).Scan(&oldHash, &response)
	if err == nil {
		if oldHash != h {
			return Result{}, conflict("idempotency key was used for another command")
		}
		var r Result
		err = decode([]byte(response), &r)
		return r, err
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return Result{}, err
	}
	if err = s.expire(tx); err != nil {
		return Result{}, err
	}
	result, err := s.execute(tx, u, c)
	if err != nil {
		return Result{}, err
	}
	if oneOf(u.Role, workerRoles...) && oneOf(c.Op, "claim", "heartbeat", "experiment", "candidate", "review", "release") {
		result.UsageCheckpoint = usageCheckpoint
	}
	// Fencing tokens are secrets: retain in the private retry record, never the activity feed.
	safe := c
	safe.Lease = ""
	if err = audit(tx, u, result.ID, c.Op, safe, s.now()); err != nil {
		return Result{}, err
	}
	_, err = tx.Exec(`INSERT INTO commands VALUES (?,?,?,?)`, u.ID, key, h, jsonText(result))
	if err != nil {
		return Result{}, err
	}
	if err = tx.Commit(); err != nil {
		return Result{}, err
	}
	return result, nil
}
func usageTotals(ctx context.Context, db interface {
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
}) (UsageTally, error) {
	tally := UsageTally{ByContributor: make(map[string]TokenCounts)}
	rows, err := db.QueryContext(ctx, `SELECT actor,sum(input_tokens),sum(output_tokens) FROM token_usage GROUP BY actor`)
	if err != nil {
		return tally, err
	}
	defer rows.Close()
	for rows.Next() {
		var actor string
		var counts TokenCounts
		if err := rows.Scan(&actor, &counts.Input, &counts.Output); err != nil {
			return tally, err
		}
		tally.ByContributor[actor] = counts
		tally.Pool.Input += counts.Input
		tally.Pool.Output += counts.Output
	}
	return tally, rows.Err()
}

func (s *Store) snapshot(u User) (State, error) {
	out := State{Assessments: []ProposalAssessment{}, Me: u, Users: []User{}, Policies: []PolicyRevision{}, Proposals: []Proposal{}, Tasks: []Task{}, Attempts: []Attempt{}, Candidates: []Candidate{}, Reviews: []Review{}, Events: []Event{}}
	tx, err := s.db.Begin()
	if err != nil {
		return out, err
	}
	defer tx.Rollback()
	public := u.ID == ""
	if !public {
		if err = s.expire(tx); err != nil {
			return out, err
		}
	}
	scan := func(query string, fn func(*sql.Rows) error) error {
		rows, e := tx.Query(query)
		if e != nil {
			return e
		}
		defer rows.Close()
		for rows.Next() {
			if e = fn(rows); e != nil {
				return e
			}
		}
		return rows.Err()
	}
	err = scan(`SELECT id,name,role FROM users WHERE id!='system' ORDER BY name`, func(r *sql.Rows) error {
		var x User
		e := r.Scan(&x.ID, &x.Name, &x.Role)
		out.Users = append(out.Users, x)
		return e
	})
	if err != nil {
		return out, err
	}
	err = scan(`SELECT id,body FROM policies ORDER BY id`, func(r *sql.Rows) error {
		var x PolicyRevision
		var raw string
		e := r.Scan(&x.ID, &raw)
		if e == nil {
			e = decode([]byte(raw), &x.Policy)
		}
		out.Policies = append(out.Policies, x)
		return e
	})
	if err != nil {
		return out, err
	}
	err = scan(`SELECT p.id,p.title,p.body,p.owner,p.state,p.revision,p.created,coalesce(s.experiment_sequence,0) FROM proposals p LEFT JOIN proposal_sources s ON s.proposal_id=p.id ORDER BY p.created DESC`, func(r *sql.Rows) error {
		var x Proposal
		e := r.Scan(&x.ID, &x.Title, &x.Body, &x.Owner, &x.State, &x.Revision, &x.Created, &x.Source)
		out.Proposals = append(out.Proposals, x)
		return e
	})
	if err != nil {
		return out, err
	}
	err = scan(`SELECT proposal_id,revision,actor,recommendation,reason FROM proposal_assessments ORDER BY proposal_id,revision,actor`, func(r *sql.Rows) error {
		var a ProposalAssessment
		if err := r.Scan(&a.Proposal, &a.Revision, &a.Actor, &a.Recommendation, &a.Reason); err != nil {
			return err
		}
		out.Assessments = append(out.Assessments, a)
		return nil
	})
	if err != nil {
		return out, err
	}
	out.Usage, err = usageTotals(context.Background(), tx)
	if err != nil {
		return out, err
	}
	err = scan(`SELECT id,proposal_id,title,body,baseline,policy_id,priority,state,revision,created FROM tasks ORDER BY priority DESC,created`, func(r *sql.Rows) error {
		var x Task
		e := r.Scan(&x.ID, &x.ProposalID, &x.Title, &x.Body, &x.Baseline, &x.PolicyID, &x.Priority, &x.State, &x.Revision, &x.Created)
		out.Tasks = append(out.Tasks, x)
		return e
	})
	if err != nil {
		return out, err
	}
	err = scan(`SELECT id,task_id,owner,stage,outcome,revision,lease_token,lease_until,lease_max,thesis,experiment,candidate_id,created FROM attempts ORDER BY created DESC`, func(r *sql.Rows) error {
		var x Attempt
		var a, b string
		e := r.Scan(&x.ID, &x.TaskID, &x.Owner, &x.Stage, &x.Outcome, &x.Revision, &x.LeaseToken, &x.LeaseUntil, &x.LeaseMax, &a, &b, &x.CandidateID, &x.Created)
		x.Thesis = []byte(a)
		x.Experiment = []byte(b)
		if x.Owner != u.ID {
			x.LeaseToken = ""
		}
		out.Attempts = append(out.Attempts, x)
		return e
	})
	if err != nil {
		return out, err
	}
	err = scan(`SELECT id,attempt_id,commit_sha,diff_hash,target,manifest,created FROM candidates ORDER BY created`, func(r *sql.Rows) error {
		var x Candidate
		var b string
		e := r.Scan(&x.ID, &x.AttemptID, &x.Commit, &x.DiffHash, &x.Target, &b, &x.Created)
		x.Manifest = []byte(b)
		out.Candidates = append(out.Candidates, x)
		return e
	})
	if err != nil {
		return out, err
	}
	err = scan(`SELECT id,candidate_id,actor,kind,check_name,verdict,body,created FROM reviews ORDER BY rowid`, func(r *sql.Rows) error {
		var x Review
		var b string
		e := r.Scan(&x.ID, &x.CandidateID, &x.Actor, &x.Kind, &x.Check, &x.Verdict, &b, &x.Created)
		x.Body = []byte(b)
		out.Reviews = append(out.Reviews, x)
		return e
	})
	if err != nil {
		return out, err
	}
	err = scan(`SELECT sequence,actor,entity,action,body,created FROM events ORDER BY sequence DESC LIMIT 100`, func(r *sql.Rows) error {
		var x Event
		var b string
		e := r.Scan(&x.Sequence, &x.Actor, &x.Entity, &x.Action, &b, &x.Created)
		x.Body = []byte(b)
		out.Events = append(out.Events, x)
		return e
	})
	if err != nil {
		return out, err
	}
	if public {
		out.publicView(s.now().Unix())
	} else {
		out.NextAction = out.suggestWork()
	}
	return out, tx.Commit()
}
func artifactExists(tx *sql.Tx, hash string) error {
	if !hashPattern.MatchString(hash) {
		return invalid("expected a SHA-256 artifact hash")
	}
	var n int
	if err := tx.QueryRow(`SELECT count(*) FROM artifacts WHERE hash=?`, hash).Scan(&n); err != nil {
		return err
	}
	if n == 0 {
		return invalid("upload evidence before referencing it")
	}
	return nil
}
func (s *Store) upload(u User, b []byte, media string) (string, error) {
	if len(b) > 4<<20 {
		return "", &problem{413, "artifact limit is 4 MiB"}
	}
	h := digest(b)
	tx, err := s.db.Begin()
	if err != nil {
		return "", err
	}
	defer tx.Rollback()
	if len(b) == 0 {
		return "", invalid("empty artifact")
	}
	_, err = tx.Exec(`INSERT OR IGNORE INTO artifacts VALUES (?,?,?,?,?)`, h, b, len(b), media, stamp(s.now()))
	if err != nil {
		return "", err
	}
	_, err = tx.Exec(`INSERT OR IGNORE INTO artifact_owners VALUES (?,?)`, h, u.ID)
	if err != nil {
		return "", err
	}
	err = audit(tx, u, h, "artifact", map[string]any{"size": len(b), "hash": h}, s.now())
	if err != nil {
		return "", err
	}
	return h, tx.Commit()
}
func missing(err error) error {
	if errors.Is(err, sql.ErrNoRows) {
		return &problem{404, "record not found"}
	}
	return err
}
func label(prefix string, n int) string { return fmt.Sprintf("%s-%d", prefix, n) }

func (s *Store) packet(u User, attemptID string) (map[string]any, error) {
	state, err := s.snapshot(u)
	if err != nil {
		return nil, err
	}
	for _, a := range state.Attempts {
		if a.ID != attemptID {
			continue
		}
		for _, t := range state.Tasks {
			if t.ID != a.TaskID {
				continue
			}
			for _, p := range state.Policies {
				if p.ID == t.PolicyID {
					packet := map[string]any{"attempt": a, "task": t, "policy": p, "report_template": reportTemplate, "vere_guide": vereGuide, "instructions": "Follow the pinned scope and conventions. Renew the lease before expiry. Submit raw evidence, not only a performance claim. Never run experiments on a production pier."}
					for _, proposal := range state.Proposals {
						if proposal.ID == t.ProposalID && proposal.Source != 0 {
							packet["source_experiment"] = proposal.Source
							break
						}
					}
					for _, c := range state.Candidates {
						if c.ID == a.CandidateID {
							packet["candidate"] = c
							break
						}
					}
					var reviews []Review
					for _, review := range state.Reviews {
						if review.CandidateID == a.CandidateID {
							reviews = append(reviews, review)
						}
					}
					if len(reviews) > 0 {
						packet["reviews"] = reviews
					}
					return packet, nil
				}
			}
		}
	}
	return nil, &problem{404, "attempt not found"}
}
