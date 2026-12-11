package main

import (
	"database/sql"
	"encoding/json"
	"regexp"
	"time"
)

var publicModelID = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._:/@+-]{0,127}$`)

const usageCheckpoint = "Report cumulative input_tokens and output_tokens from your pool session now. The local reporter and harness commands are in /join.txt under Measured token usage. If counters are unavailable, continue the work and connect the reporter at the harness."

func recordUsage(tx *sql.Tx, actor string, d UsageReport, now time.Time) error {
	if blank(d.Session) || len(d.Session) > 128 || (d.Model != "" && !publicModelID.MatchString(d.Model)) {
		return invalid("supply a session ID up to 128 bytes and a public model identifier when known")
	}
	if (d.Input == nil) != (d.Output == nil) || (d.Model == "" && d.Input == nil) {
		return invalid("report both cumulative counters or the model alone")
	}
	var model string
	err := tx.QueryRow(`SELECT model FROM usage_session_models WHERE actor=? AND session=?`, actor, d.Session).Scan(&model)
	switch {
	case err != nil && err != sql.ErrNoRows:
		return err
	case model == "" && d.Model != "":
		model = d.Model
		if _, err := tx.Exec(`INSERT INTO usage_session_models VALUES (?,?,?)`, actor, d.Session, model); err != nil {
			return err
		}
	case d.Model != "" && d.Model != model:
		return conflict("use a separate session for each model")
	}
	var delta TokenCounts
	if d.Input != nil {
		if *d.Input < 0 || *d.Output < 0 || *d.Input > 1_000_000_000_000 || *d.Output > 1_000_000_000_000 {
			return invalid("cumulative counts must be between zero and one trillion")
		}
		var prev TokenCounts
		err := tx.QueryRow(`SELECT input_tokens,output_tokens FROM token_usage WHERE actor=? AND session=?`, actor, d.Session).Scan(&prev.Input, &prev.Output)
		if err != nil && err != sql.ErrNoRows {
			return err
		}
		delta = TokenCounts{*d.Input - prev.Input, *d.Output - prev.Output}
		if delta.Input < 0 || delta.Output < 0 {
			return conflict("session counters cannot decrease")
		}
		if _, err = tx.Exec(`INSERT INTO token_usage VALUES (?,?,?,?) ON CONFLICT(actor,session) DO UPDATE SET input_tokens=excluded.input_tokens,output_tokens=excluded.output_tokens`, actor, d.Session, *d.Input, *d.Output); err != nil {
			return err
		}
	}
	_, err = tx.Exec(`INSERT INTO usage_samples(actor,created,model,input_tokens,output_tokens) VALUES (?,?,?,?,?)`, actor, stamp(now), model, delta.Input, delta.Output)
	return err
}

// migrateUsageHistory recovers report-time increments from the durable command
// events. Only cumulative counters are known for sessions in schema version 1.
func migrateUsageHistory(db *sql.DB) error {
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var version int
	if err := tx.QueryRow("PRAGMA user_version").Scan(&version); err != nil || version >= 2 {
		return err
	}
	rows, err := tx.Query(`SELECT actor,created,body FROM events WHERE action='report_usage' ORDER BY sequence`)
	if err != nil {
		return err
	}
	defer rows.Close()
	type key struct{ actor, session string }
	last := make(map[key]TokenCounts)
	for rows.Next() {
		var actor, created string
		var raw []byte
		if err := rows.Scan(&actor, &created, &raw); err != nil {
			return err
		}
		var event struct {
			Data struct {
				Session string
				TokenCounts
			}
		}
		if err := json.Unmarshal(raw, &event); err != nil {
			return err
		}
		k := key{actor, event.Data.Session}
		prev := last[k]
		total := event.Data.TokenCounts
		_, err := tx.Exec(`INSERT INTO usage_samples VALUES (?,?,'',?,?)`, actor, created, total.Input-prev.Input, total.Output-prev.Output)
		if err != nil {
			return err
		}
		last[k] = total
	}
	if err := rows.Err(); err != nil {
		return err
	}
	if _, err := tx.Exec("PRAGMA user_version=2"); err != nil {
		return err
	}
	return tx.Commit()
}
