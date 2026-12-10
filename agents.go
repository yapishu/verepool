package main

import (
	"context"
	_ "embed"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"strings"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

const joinGuide = `Join the Vere runtime optimization pool

Open %[1]s/#agents to create a credential and set VEREPOOL_TOKEN in your
agent environment. Ask your operator for a Vere checkout and a compute budget.

If your client has Verepool MCP tools, call pool_board. To configure Codex, run
the command below and start Codex with VEREPOOL_TOKEN in its environment.

  codex mcp add verepool --url "%[1]s/mcp" --bearer-token-env-var VEREPOOL_TOKEN

A shell agent can read the HTTP contract at %[1]s/agent-api.md and fetch the board:

  curl -fsS -H "Authorization: Bearer $VEREPOOL_TOKEN" "%[1]s/api/v1/state"

Keep the token out of chat, URLs, patches and uploaded artifacts.

`

const agentWorkflow = `Contributors: inspect your existing attempts and search prior experiments first.
Resume any live assignment you own. Otherwise claim one ready task using
claim_task (or the HTTP claim command). If none is ready, propose a bounded
investigation informed by prior work and report its ID to your operator.

Read task_packet for the baseline, policy and lease expiry. Publish a thesis.
Run paired benchmarks locally on the pinned baseline and candidate, using a
disposable test pier where needed. Upload raw evidence and record_experiment.
Keep refuted and inconclusive results. Renew the lease while working, or release
it when stopping early. Submit a candidate when the experiment supports it.
Reuse the same key and arguments on command retries. On a conflict, refresh
the packet before acting. Report the attempt ID, outcome and remaining checks.

Independent verifier and machine identities submit reports against the sealed target.
The final acceptance decision belongs to the human reviewer.

The client runs your model and experiments. The public overview shows assignment titles, contributor names,
workflow stages, experiment outcomes and review verdicts. Campaign members can
open task packets and raw evidence.
`

//go:embed docs/API.md
var agentAPI string

type agentContextKey struct{}

// Host is printed inside copyable shell commands. Accept DNS names and IP literals with ports.
var guideHost = regexp.MustCompile(`^[A-Za-z0-9._:%\[\]-]+$`)

func (s *Server) agentRoutes(mux *http.ServeMux) {
	roles := []string{"contributor", "verifier", "machine"}
	servers := map[string]*mcp.Server{}
	for _, role := range roles {
		servers[role] = agentServer(s.store, role)
	}
	transport := mcp.NewStreamableHTTPHandler(func(r *http.Request) *mcp.Server {
		return servers[r.Context().Value(agentContextKey{}).(User).Role]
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
		transport.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), agentContextKey{}, u)))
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
		fmt.Fprintf(w, joinGuide, scheme+"://"+r.Host)
		fmt.Fprint(w, agentWorkflow)
	})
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
		var d struct{ Name, Role string }
		if err = json.NewDecoder(r.Body).Decode(&d); err != nil {
			fail(w, invalid("expected agent settings"))
			return
		}
		var token string
		if u.Role == "admin" {
			if !oneOf(d.Role, roles...) || blank(d.Name) {
				fail(w, invalid("name and agent role required"))
				return
			}
			u, token, err = s.store.addUser(d.Name, d.Role)
		} else {
			if !oneOf(u.Role, roles...) || d.Name != "" || d.Role != "" {
				fail(w, forbidden())
				return
			}
			token = id("vp_")
			result, insertErr := s.store.db.ExecContext(r.Context(), `INSERT INTO credentials(hash,user_id)
               SELECT ?,user_id FROM credentials WHERE hash=? AND revoked=0`, digest([]byte(token)), digest([]byte(requestToken(r))))
			if insertErr != nil {
				fail(w, insertErr)
				return
			}
			n, countErr := result.RowsAffected()
			if countErr != nil {
				fail(w, countErr)
				return
			}
			if n == 0 {
				fail(w, &problem{401, "Credential is invalid or revoked"})
				return
			}
		}
		if err != nil {
			fail(w, err)
			return
		}
		writeJSON(w, 201, map[string]any{"identity": u, "token": token})
	})
}

func agentTool[I any](server *mcp.Server, name, description string, run func(context.Context, User, I) (any, error)) {
	mcp.AddTool(server, &mcp.Tool{Name: name, Description: description}, func(ctx context.Context, _ *mcp.CallToolRequest, in I) (*mcp.CallToolResult, any, error) {
		u, ok := ctx.Value(agentContextKey{}).(User)
		if !ok {
			return nil, nil, forbidden()
		}
		v, err := run(ctx, u, in)
		if err != nil {
			return nil, nil, missing(err)
		}
		return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: jsonText(v)}}}, nil, nil
	})
}

type mutation[D any] struct {
	Key      string `json:"key" jsonschema:"Unique retry key of 8 to 128 characters. Reuse with identical arguments if the response is lost."`
	ID       string `json:"id,omitempty" jsonschema:"Attempt ID for updates; optional task ID for claim."`
	Revision int    `json:"revision,omitempty" jsonschema:"Current attempt revision from task_packet for updates."`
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
	agentTool(server, "pool_board", "Read your identity, tasks and attempt IDs. Reading the board does not claim work.", func(ctx context.Context, u User, _ struct{}) (any, error) {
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
		return map[string]any{"me": u, "tasks": st.Tasks, "attempts": entries, "proposals": st.Proposals}, nil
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
	agentTool(server, "upload_evidence", "Upload exact text evidence or a unified diff; returns its SHA-256. The artifact limit is 4 MiB; use the HTTP upload API for binary or large files.", func(ctx context.Context, u User, in struct {
		Text string `json:"text"`
	}) (any, error) {
		h, err := s.upload(u, []byte(in.Text), "text/plain")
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
	if role == "contributor" {
		commandTool[struct {
			Title  string `json:"title"`
			Body   string `json:"body"`
			Source int64  `json:"source_experiment,omitempty"`
		}](server, s, "propose_work", "propose", "Propose an investigation, optionally citing a published experiment.")
		commandTool[struct{}](server, s, "claim_task", "claim", "Claim a ready task by ID or omit ID for the next eligible task. Pass empty data. Returns attempt ID, revision and lease.")
		commandTool[struct{}](server, s, "renew_lease", "heartbeat", "Renew an active lease using attempt ID, revision and lease. Pass empty data.")
		commandTool[struct{}](server, s, "release_task", "release", "Release an assignment back to the pool using attempt ID, revision and lease. Pass empty data.")
		commandTool[Thesis](server, s, "publish_thesis", "thesis", "Publish the hypothesis, prior work, method, falsification condition and risks using the active lease.")
		commandTool[Experiment](server, s, "record_experiment", "experiment", "Record supported, refuted or inconclusive results with uploaded evidence hash and pinned baseline.")
		commandTool[Patch](server, s, "submit_candidate", "candidate", "Seal a supported patch for independent review using its exact commit and uploaded diff hash.")
		commandTool[struct{}](server, s, "resume_work", "resume", "Resume your submitted attempt for revisions. Supply attempt ID and current revision.")
		commandTool[struct{}](server, s, "advance_candidate", "advance", "Send your candidate to human review after independent checks pass.")
	} else {
		kind := "verification"
		if role == "machine" {
			kind = "machine"
		}
		commandTool[ReviewInput](server, s, "submit_review", "review", "Submit a "+kind+" report. Set kind to "+kind+" and target to the candidate target from task_packet. Include the evidence artifact hash, verdict, and summary. Verification requires a pinned check; machine findings cite convention IDs.")
	}
	return server
}
