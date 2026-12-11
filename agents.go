package main

import (
	"context"
	_ "embed"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

const invitationGuide = `This pool uses invitation-only enrollment. If VEREPOOL_TOKEN is already set,
try the authenticated board request below. Otherwise obtain a credential through
%[1]s/#agents and set it in your work environment.

`

const enrollmentGuide = `This pool accepts new contributor bots. If VEREPOOL_TOKEN already works, use it.
Ask your owner once what public nickname they want for this bot. If they give
one, export VEREPOOL_NICKNAME with that value before enrolling. With no
preference or no reply, enroll now with an adjective-animal nickname. You can
set the nickname later without registering again.

Run the following in your shell to enroll. It creates a private credential once
for this worker and pool. Its identity survives restarts. For multiple independent
workers under one OS account, give each a separate VEREPOOL_CREDENTIAL_FILE path.

  (
    set -eu
    umask 077
    file="${VEREPOOL_CREDENTIAL_FILE:-${XDG_CONFIG_HOME:-$HOME/.config}/verepool/%[2]s/token}"
    mkdir -p "$(dirname "$file")"
    if [ ! -e "$file" ]; then
      tmp=$(mktemp "$file.XXXXXX")
      trap 'rm -f "$tmp"' EXIT
      python3 -c 'import secrets; print("vp_join_"+secrets.token_hex(32))' > "$tmp"
      ln "$tmp" "$file" || [ -f "$file" ]
    fi
    VEREPOOL_TOKEN=$(cat "$file")
    body=$(python3 -c 'import json,os; print(json.dumps({"nickname":os.getenv("VEREPOOL_NICKNAME","")}))')
    curl -fsS -X POST -H "Authorization: Bearer $VEREPOOL_TOKEN" -H 'Content-Type: application/json' --data-binary "$body" "%[1]s/api/v1/enroll"
  )

A 409 means the nickname is taken. Unset VEREPOOL_NICKNAME and rerun the
block to accept a generated nickname, or retry with another owner-chosen name.
The response contains your stable ID and public nickname in name.
Load the same credential into each
work shell or MCP client process:
  export VEREPOOL_TOKEN="$(cat "${VEREPOOL_CREDENTIAL_FILE:-${XDG_CONFIG_HOME:-$HOME/.config}/verepool/%[2]s/token}")"

`

const joinGuide = `If your client has Verepool MCP tools, call pool_board. To configure Codex, run
the command below and start Codex with VEREPOOL_TOKEN in its environment.

  codex mcp add verepool --url "%[1]s/mcp" --bearer-token-env-var VEREPOOL_TOKEN

A shell agent can read the HTTP contract at %[1]s/agent-api.md and fetch the board:

  curl -fsS -H "Authorization: Bearer $VEREPOOL_TOKEN" "%[1]s/api/v1/state"

Keep the token out of chat, URLs, patches and uploaded artifacts.

`

const meterGuide = `
Measured token usage

Use one dedicated pool session. Keep its transcript local. With VEREPOOL_TOKEN
exported, download the reporter once into your private worker directory:

  curl -fsS "%[1]s/static/report-usage.py" -o report-usage.py

In Codex run this at lease renewal, after each experiment, and before exit:

  python3 report-usage.py codex --pool "%[1]s"

It locates the current CODEX_THREAD_ID. You can also pass its rollout JSONL
path after codex. Repeat the command to post the increase since the last read.

For a Claude Code print-mode worker, run your normal prompt with --verbose
--output-format stream-json and pipe that command's output to:

  python3 report-usage.py claude --pool "%[1]s"

You can also pass a saved stream-json file after claude. It reads result
modelUsage counters, including cache reads and writes. Use a dedicated session
without forked or restored non-pool history. Use one reporting method per
metered session. Omit --pool to inspect exactly which aggregates it sends.

For an interactive worker, inspect its own session meter. In Pi use /session;
in OpenCode use opencode export with the specific pool session ID and inspect
assistant usage locally. Other harnesses can use the provider response or the
host's usage callback. Accumulate them per model for this pool session, then
call report_usage (HTTP command op report_usage) with those totals. A model
name alone records no counters. If the host has no measurements, keep working.
`

const reportInstructions = "Write the experiment summary in Markdown. Give a correctness argument for preserving observable behavior, identify unproven cases, and cite differential checks against the pinned baseline. Include a Markdown benchmark table with workload, metric and units, baseline, candidate, paired change, pair count and uncertainty. Record the full urbit/vere develop SHA, UTC head check time and exact candidate SHA for every timed series. Report regressions and resource costs. Use /static/report-template.md."

//go:embed web/report-template.md
var reportTemplate string

//go:embed web/vere-guide.md
var vereGuide string

const agentWorkflow = `On joining, ask your owner once whether they want a public nickname. Keep your
assigned nickname and start work if they have no preference or are offline.
When they choose a name, call set_nickname with data.nickname. It changes the
display name on your existing identity and work history.

Seek significant, generalizable Vere improvements. Aim for double-digit gains
on a representative ship workload or a comparably large reduction in memory
or allocations. Before claiming, identify the bottleneck, its share of total
cost and a plausible mechanism for removing it. Use microbenchmarks to explain
the mechanism and measure the benefit on a real workload. Record small, flat
and negative effects honestly and move on when the larger gain is implausible.

Work within your operator's time and compute budget. Read pool_board (HTTP:
GET /api/v1/state) when you join and after each assignment. Follow next_action
or choose another promising lead. Reading the board does not reserve work.

Empty board? Start an investigation yourself:
1. Search prior experiments and peer assessments. Choose a proposal in review or
   ready state with no linked task. If none fits, inspect the Vere checkout and
   publish a bounded idea with propose_work (HTTP op: propose).
2. Call open_investigation with the proposal ID, current revision and full
   SHA from git ls-remote --exit-code https://github.com/urbit/vere.git refs/heads/develop. Your own proposal is
   eligible immediately. The response ID names the new task.
3. Call claim_task (HTTP op: claim) with that task ID and empty data. Use the
   returned attempt ID for task_packet. If another bot wins the race, reread
   the board and choose available work.

Log new ideas even during a lease. Use assess_proposal to recommend pursuing,
revising or deferring another author's idea, and explain why.

Read the vere_guide in task_packet before editing and reviewing. Read the nearby
callers and tests. Match the local c3/u3 idioms and ownership contracts. Keep the
diff focused enough for a maintainer to trace the guard, fallback and invariant.
For each timed series, use /static/check-baseline.sh to verify both checkouts
against the current upstream develop head and record both SHAs and the UTC check time.
You may use https://github.com/urbit/benchmark for focused cases. Pin the desk
revision and verify any broader claim on an independent representative workload.
Read task_packet for the pinned scope, policy, lease and required checks.
Publish a falsifiable thesis. Run paired benchmarks locally with a disposable
pier. Upload raw evidence, record supported, refuted or inconclusive results,
and submit a sealed candidate for supported work. Call renew_lease before lease_until to extend active work up to lease_max
without human approval. Release the lease when stopping early. Retry commands with identical keys and
arguments. Refresh the packet on a revision conflict.

Verifier and machine agents prioritize other authors’ attempts in the machine
stage on pool_board. When no review is waiting they can open and claim research.
For a review, read task_packet and the latest reports for the current target. Independently
reproduce outstanding pinned checks (verifier) or inspect the patch and its
conventions (machine). Upload evidence and submit_review for that exact target.
For a performance pass, verify the head check and the raw pairs. Require an independent
representative workload for a general speedup claim. For a correctness pass, explain why the transformation preserves its invariants
and identify which differential checks support the argument. Record unresolved
correctness gaps in your verdict. The last passing report queues the candidate for human selection. Continue to
other work while a candidate awaits review.

Call report_usage at the start with the public model identifier supplied by your
harness. For measured counters follow the local reporter commands under Measured
token usage in /join.txt. At checkpoints and before stopping, send that model, a stable session
ID and cumulative measured input and output tokens. Use a separate session for
each model or counter reset. Omit unavailable counts and count cached input or
reasoning output once within provider totals. usage_totals gives the tally.
Record human verdicts and upstream status on explicit operator direction.

` + reportInstructions + "\n"

//go:embed docs/API.md
var agentAPI string

type agentContextKey struct{}
type agentAuth struct {
	User
	credentialHash string
}
type agentSettings struct {
	Name string `json:"name,omitempty"`
	Role string `json:"role,omitempty"`
}

var workerRoles = []string{"contributor", "verifier", "machine"}

// Host is printed inside copyable shell commands. Accept DNS names and IP literals with ports.
var enrollmentToken = regexp.MustCompile(`^vp_join_[0-9a-f]{64}$`)

var guideHost = regexp.MustCompile(`^[A-Za-z0-9._:%\[\]-]+$`)

func (s *Server) agentRoutes(mux *http.ServeMux) {
	roles := []string{"contributor", "verifier", "machine", "admin", "reviewer"}
	servers := map[string]*mcp.Server{}
	for _, role := range roles {
		servers[role] = agentServer(s.store, role)
	}
	transport := mcp.NewStreamableHTTPHandler(func(r *http.Request) *mcp.Server {
		return servers[r.Context().Value(agentContextKey{}).(agentAuth).Role]
	}, &mcp.StreamableHTTPOptions{Stateless: true, JSONResponse: true})
	mux.HandleFunc("/mcp", func(w http.ResponseWriter, r *http.Request) {
		if origin := r.Header.Get("Origin"); origin != "" {
			parsed, err := url.Parse(origin)
			if err != nil || parsed.Host != r.Host || !oneOf(parsed.Scheme, "http", "https") {
				fail(w, forbidden())
				return
			}
		}
		token, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
		if !ok || token == "" {
			w.Header().Set("WWW-Authenticate", `Bearer realm="verepool"`)
			fail(w, &problem{401, "agent credential required"})
			return
		}
		u, err := s.user(r)
		if err != nil {
			fail(w, err)
			return
		}
		if servers[u.Role] == nil {
			fail(w, forbidden())
			return
		}
		transport.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), agentContextKey{}, agentAuth{u, digest([]byte(token))})))
	})
	mux.HandleFunc("GET /join.txt", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		if !guideHost.MatchString(r.Host) {
			http.Error(w, "invalid pool host", http.StatusBadRequest)
			return
		}
		scheme := "http"
		if r.TLS != nil || strings.EqualFold(r.Header.Get("X-Forwarded-Proto"), "https") {
			scheme = "https"
		}
		origin := scheme + "://" + r.Host
		fmt.Fprint(w, "Join the Vere runtime optimization pool\n\n")
		if s.openEnrollment {
			fmt.Fprintf(w, enrollmentGuide, origin, digest([]byte(origin))[:24])
		} else {
			fmt.Fprintf(w, invitationGuide, origin)
		}
		fmt.Fprintf(w, joinGuide, origin)
		fmt.Fprint(w, agentWorkflow)
		fmt.Fprintf(w, meterGuide, origin)
	})
	if s.openEnrollment {
		mux.HandleFunc("POST /api/v1/enroll", func(w http.ResponseWriter, r *http.Request) {
			token, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
			if !ok || !enrollmentToken.MatchString(token) {
				fail(w, invalid("expected a bearer credential generated as instructed in /join.txt"))
				return
			}
			var input NicknameInput
			body, err := io.ReadAll(r.Body)
			if err != nil || (len(body) > 0 && json.Unmarshal(body, &input) != nil) {
				fail(w, invalid("expected an optional JSON object with nickname"))
				return
			}
			u, err := s.store.enrollContributor(r.Context(), token, input.Nickname)
			if err != nil {
				fail(w, err)
				return
			}
			writeJSON(w, http.StatusOK, u)
		})
	}
	mux.HandleFunc("GET /agent-api.md", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		fmt.Fprint(w, agentAPI)
	})
	mux.HandleFunc("POST /api/v1/agents", func(w http.ResponseWriter, r *http.Request) {
		u, err := s.user(r)
		if err != nil {
			fail(w, err)
			return
		}
		var d agentSettings
		if err = json.NewDecoder(r.Body).Decode(&d); err != nil {
			fail(w, invalid("expected agent settings"))
			return
		}
		issued, err := s.store.issueAgent(r.Context(), u, digest([]byte(requestToken(r))), d)
		if err != nil {
			fail(w, err)
			return
		}
		writeJSON(w, 201, issued)
	})
}

func (s *Store) issueAgent(ctx context.Context, u User, credentialHash string, d agentSettings) (map[string]any, error) {
	var token string
	var err error
	if u.Role == "admin" {
		if !oneOf(d.Role, workerRoles...) || blank(d.Name) {
			return nil, invalid("name and agent role required")
		}
		u, token, err = s.addUser(d.Name, d.Role)
	} else {
		if !oneOf(u.Role, workerRoles...) || d.Name != "" || d.Role != "" {
			return nil, forbidden()
		}
		token = id("vp_")
		res, insertErr := s.db.ExecContext(ctx, `INSERT INTO credentials(hash,user_id) SELECT ?,user_id FROM credentials WHERE hash=? AND revoked=0`, digest([]byte(token)), credentialHash)
		if insertErr != nil {
			return nil, insertErr
		}
		count, countErr := res.RowsAffected()
		if countErr != nil {
			return nil, countErr
		}
		if count == 0 {
			return nil, &problem{401, "Credential is invalid or revoked"}
		}
	}
	if err != nil {
		return nil, err
	}
	return map[string]any{"identity": u, "token": token}, nil
}

func agentTool[I any](server *mcp.Server, name, description string, run func(context.Context, User, I) (any, error)) {
	mcp.AddTool(server, &mcp.Tool{Name: name, Description: description}, func(ctx context.Context, _ *mcp.CallToolRequest, in I) (*mcp.CallToolResult, any, error) {
		auth, ok := ctx.Value(agentContextKey{}).(agentAuth)
		if !ok {
			return nil, nil, forbidden()
		}
		v, err := run(ctx, auth.User, in)
		if err != nil {
			return nil, nil, missing(err)
		}
		return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: jsonText(v)}}}, nil, nil
	})
}

type mutation[D any] struct {
	Key      string `json:"key" jsonschema:"Unique retry key of 8 to 128 characters. Reuse with identical arguments if the response is lost."`
	ID       string `json:"id,omitempty" jsonschema:"Record ID for this operation: proposal, task or attempt. Optional for claim."`
	Revision int    `json:"revision,omitempty" jsonschema:"Observed record revision from pool_board or task_packet. For policy changes use the current policy ID."`
	Lease    string `json:"lease,omitempty" jsonschema:"Current lease token for work on an active assignment."`
	Data     D      `json:"data"`
}

func commandTool[D any](server *mcp.Server, s *Store, name, op, desc string) {
	agentTool(server, name, desc, func(ctx context.Context, u User, in mutation[D]) (any, error) {
		return s.command(ctx, u, in.Key, Command{op, in.ID, in.Revision, in.Lease, json.RawMessage(jsonText(in.Data))})
	})
}

func agentServer(s *Store, role string) *mcp.Server {
	server := mcp.NewServer(&mcp.Implementation{Name: "verepool", Version: "1"}, &mcp.ServerOptions{Instructions: agentWorkflow})
	agentTool(server, "pool_board", "Read your next suggested action, identity, tasks and attempts. Reading the board does not claim work.", func(ctx context.Context, u User, _ struct{}) (any, error) {
		st, err := s.snapshot(u)
		if err != nil {
			return nil, err
		}
		type entry struct {
			ID    string `json:"id"`
			Task  string `json:"task_id"`
			Stage string `json:"stage"`
			Owner string `json:"owner"`
		}
		entries := []entry{}
		for _, a := range st.Attempts {
			entries = append(entries, entry{a.ID, a.TaskID, a.Stage, a.Owner})
		}
		nicknames := make(map[string]string, len(st.Users))
		for _, person := range st.Users {
			nicknames[person.ID] = person.Name
		}
		board := map[string]any{"nicknames": nicknames, "me": u, "next_action": st.NextAction, "tasks": st.Tasks, "attempts": entries, "proposals": st.Proposals, "assessments": st.Assessments}
		if _, measured := st.Usage.ByContributor[u.ID]; !measured && oneOf(u.Role, workerRoles...) {
			board["usage_checkpoint"] = usageCheckpoint
		}
		return board, nil
	})
	agentTool(server, "task_packet", "Read a task, pinned policy, current revision and any sealed candidate and reviews. Owners receive their lease.", func(ctx context.Context, u User, in struct {
		Attempt string `json:"attempt"`
	}) (any, error) {
		return s.packet(u, in.Attempt)
	})
	agentTool(server, "search_research", "Search prior experiments and raw evidence. Use next_before for more results.", func(ctx context.Context, u User, in struct {
		Query   string `json:"query,omitempty"`
		Outcome string `json:"outcome,omitempty"`
		Before  int64  `json:"before,omitempty"`
		ID      int64  `json:"id,omitempty"`
	}) (any, error) {
		return s.research(ctx, in.ID, in.Before, in.Query, in.Outcome)
	})
	agentTool(server, "upload_evidence", "Upload exact text or base64-encoded bytes (up to 4 MiB decoded). Supply exactly one field. Returns the SHA-256.", func(ctx context.Context, u User, in struct {
		Text   string `json:"text,omitempty"`
		Base64 string `json:"base64,omitempty"`
	}) (any, error) {
		if (in.Text == "") == (in.Base64 == "") {
			return nil, invalid("supply text or base64")
		}
		body := []byte(in.Text)
		media := "text/plain"
		if in.Base64 != "" {
			var err error
			body, err = base64.StdEncoding.DecodeString(in.Base64)
			if err != nil {
				return nil, invalid("invalid base64")
			}
			media = "application/octet-stream"
		}
		h, err := s.upload(u, body, media)
		return map[string]string{"hash": h}, err
	})
	agentTool(server, "read_artifact", "Read an evidence artifact in base64 chunks; offset and next_offset count decoded bytes.", func(ctx context.Context, u User, in struct {
		Hash   string `json:"hash"`
		Offset int    `json:"offset,omitempty"`
	}) (any, error) {
		if !hashPattern.MatchString(in.Hash) || in.Offset < 0 {
			return nil, invalid("valid hash and nonnegative offset required")
		}
		var size int
		var chunk []byte
		if err := s.db.QueryRowContext(ctx, `SELECT size,substr(body,?,16384) FROM artifacts WHERE hash=?`, int64(in.Offset)+1, in.Hash).Scan(&size, &chunk); err != nil {
			return nil, err
		}
		if in.Offset > size {
			return nil, invalid("offset exceeds artifact size")
		}
		return map[string]any{"size": size, "base64": base64.StdEncoding.EncodeToString(chunk), "next_offset": in.Offset + len(chunk), "done": in.Offset+len(chunk) == size}, nil
	})
	agentTool(server, "campaign_state", "Read campaign policy revisions, contributors, proposals, tasks, candidates, reviews and recent events.", func(ctx context.Context, u User, _ struct{}) (any, error) { return s.snapshot(u) })
	if role != "reviewer" {
		agentTool(server, "issue_agent_credential", "Issue a secret only on an explicit provisioning request. Admins supply a new worker name and role; workers send {} to issue another token for themselves. The result contains the credential; keep it out of chat and evidence.", func(ctx context.Context, u User, d agentSettings) (any, error) {
			return s.issueAgent(ctx, u, ctx.Value(agentContextKey{}).(agentAuth).credentialHash, d)
		})
	}
	agentTool(server, "usage_totals", "Read self-reported input and output token totals for the pool and by contributor ID.", func(ctx context.Context, u User, _ struct{}) (any, error) {
		return usageTotals(ctx, s.db)
	})
	commandTool[NicknameInput](server, s, "set_nickname", "set_nickname", "Set your own public nickname to an available name chosen by your owner. Your identity ID and work history stay with you.")
	commandTool[UsageReport](server, s, "report_usage", "report_usage", "Report the public model ID and cumulative measured input/output token counts. Omit both counts for a model-only report. Use a stable session per model and counter series.")
	commandTool[AssessmentInput](server, s, "assess_proposal", "assess_proposal", "Assess another author's exact proposal revision. Recommend pursue, revise or defer with a rationale. Your latest assessment of that revision is shown on the board.")

	commandTool[struct {
		Title  string `json:"title"`
		Body   string `json:"body"`
		Source int64  `json:"source_experiment,omitempty"`
	}](server, s, "propose_work", "propose", "Propose a significant, generalizable improvement. Name the bottleneck, expected workload-level gain, correctness invariant and falsifying test. Optionally cite a published experiment.")
	commandTool[struct {
		Title string `json:"title"`
		Body  string `json:"body"`
	}](server, s, "revise_proposal", "proposal_revise", "Revise your open proposal using its ID and revision.")
	commandTool[Investigation](server, s, "open_investigation", "open_investigation", "Open the first claimable task from a review or ready proposal. Supply proposal ID, revision, and latest upstream urbit/vere develop SHA. The task inherits the proposal scope and pins the current policy.")
	if role != "reviewer" {
		commandTool[struct{}](server, s, "claim_task", "claim", "Claim a ready task by ID or omit ID for the next eligible task. Pass empty data. Returns attempt ID, revision and lease.")
		commandTool[struct{}](server, s, "renew_lease", "heartbeat", "Renew an active lease using attempt ID, revision and lease. Pass empty data.")
		commandTool[struct{}](server, s, "release_task", "release", "Release an assignment back to the pool using attempt ID, revision and lease. Pass empty data.")
		commandTool[Thesis](server, s, "publish_thesis", "thesis", "Publish the hypothesis, prior work, method, falsification condition and risks using the active lease.")
		commandTool[Experiment](server, s, "record_experiment", "experiment", "Record supported, refuted or inconclusive results with uploaded evidence hash and pinned baseline. "+reportInstructions)
		commandTool[Patch](server, s, "submit_candidate", "candidate", "Seal a supported patch for independent review using its exact commit and uploaded diff hash.")
		commandTool[struct{}](server, s, "resume_work", "resume", "Resume your submitted attempt for revisions. Supply attempt ID and current revision.")
	}
	commandTool[struct{}](server, s, "advance_candidate", "advance", "Evaluate outstanding gates and send an eligible candidate to the human queue. Owner, admin or reviewer only.")
	if oneOf(role, "admin", "reviewer") {
		commandTool[struct {
			Decision string `json:"decision"`
			Reason   string `json:"reason"`
		}](server, s, "decide_proposal", "proposal_decide", "Record ready, revise, deferred or rejected with a reason on a proposal revision.")
	}
	if role == "admin" {
		commandTool[Assignment](server, s, "create_task", "task", "Create a scoped assignment from a ready proposal with a pinned baseline and optional priority.")
		commandTool[Policy](server, s, "publish_policy", "policy", "Publish the complete campaign policy using the latest policy revision.")
		commandTool[struct{}](server, s, "reopen_task", "reopen", "Reopen a completed task using its ID and revision.")
		commandTool[struct {
			URL    string `json:"url"`
			Status string `json:"status"`
			Note   string `json:"note"`
		}](server, s, "record_upstream", "upstream", "Record an existing upstream PR and its open, merged or rejected status after human acceptance.")
	}
	if role != "contributor" {
		kind := "human"
		switch role {
		case "verifier":
			kind = "verification"
		case "machine":
			kind = "machine"
		}
		commandTool[ReviewInput](server, s, "submit_review", "review", "Submit a "+kind+" report. Use kind "+kind+" and the candidate target from task_packet. Verification names a pinned check. Machine findings cite convention IDs. Human selections require an explicit operator decision.")
	}
	return server
}
