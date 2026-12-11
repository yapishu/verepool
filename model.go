package main

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"regexp"
	"strings"
	"time"
)

type User struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	Role string `json:"role"`
}
type Convention struct {
	ID        string `json:"id"`
	Rule      string `json:"rule"`
	Source    string `json:"source"`
	Authority string `json:"authority"`
}
type Policy struct {
	Name            string            `json:"name"`
	Scope           string            `json:"scope"`
	Workloads       []string          `json:"workloads"`
	RequiredChecks  []string          `json:"required_checks"`
	CheckCriteria   map[string]string `json:"check_criteria"`
	Conventions     []Convention      `json:"conventions"`
	LeaseMinutes    int               `json:"lease_minutes"`
	MaxLeaseMinutes int               `json:"max_lease_minutes"`
	MaxActive       int               `json:"max_active_per_contributor"`
	RequireCitation bool              `json:"require_citation"`
}
type PolicyRevision struct {
	ID     int    `json:"id"`
	Policy Policy `json:"policy"`
}

func defaultPolicy() Policy {
	return Policy{
		Name: "Make Vere go fast", Scope: "Upstreamable improvements to the noun runtime and Hoon compiler.",
		Workloads:      []string{"Noun runtime", "Hoon compilation", "Boot and replay regressions"},
		RequiredChecks: []string{"correctness", "performance", "resources"}, LeaseMinutes: 240, MaxLeaseMinutes: 1440, MaxActive: 1, RequireCitation: true,
		CheckCriteria: map[string]string{
			"correctness": "Compare final subjects and observable failures on valid and malformed inputs. Record coverage and limitations.",
			"performance": "Check urbit/vere develop at the start of each benchmark series. Record its full SHA, UTC check time, candidate SHA and raw pairs. Confirm desk results on an independent representative workload before claiming a general gain.",
			"resources":   "Report peak memory, allocation, sharing and dirty-page costs where relevant. Use the task’s predeclared numerical regression budgets for verification.",
		},
		Conventions: []Convention{
			{"c3-style", "Use the surrounding c3 names, type suffixes, indentation and function header comments.", "https://github.com/urbit/vere/blob/develop/doc/spec/u3.md", "documented"},
			{"ownership", "Preserve u3 ownership contracts; inspect declarations and callers.", "https://github.com/urbit/vere/blob/develop/doc/spec/u3.md", "documented"},
			{"observable-errors", "Preserve observable failure behavior for valid and malformed nouns.", "https://github.com/urbit/vere/pull/1189", "architectural"},
			{"sharing", "Account for sharing, allocation and dirty-page costs.", "https://urbitsystems.tech/ustj/v03-i01/mss1.html", "architectural"},
			{"scope", "Justify added complexity with exercised workloads; separate independent changes.", "https://github.com/urbit/vere/pull/1190", "advisory"},
		},
	}
}
func (p Policy) validate() error {
	if blank(p.Name) || blank(p.Scope) || len(p.Workloads) == 0 || len(p.RequiredChecks) == 0 {
		return invalid("name, scope, workloads and required checks are required")
	}
	if p.LeaseMinutes < 1 || p.LeaseMinutes > 1440 || p.MaxLeaseMinutes < p.LeaseMinutes || p.MaxLeaseMinutes > 10080 || p.MaxActive < 1 || p.MaxActive > 100 {
		return invalid("invalid lease or contributor limits")
	}
	seen := map[string]bool{}
	for _, s := range p.RequiredChecks {
		if blank(s) || seen[s] {
			return invalid("check names must be nonempty and unique")
		}
		seen[s] = true
	}
	seen = map[string]bool{}
	for _, c := range p.Conventions {
		if blank(c.ID) || seen[c.ID] || blank(c.Rule) || !webURL(c.Source) {
			return invalid("conventions need unique IDs, rules and source URLs")
		}
		seen[c.ID] = true
		if !oneOf(c.Authority, "documented", "architectural", "observed", "advisory") {
			return invalid("invalid convention authority")
		}
	}
	return nil
}

type Proposal struct {
	Source   int64  `json:"source_experiment,omitempty"`
	ID       string `json:"id"`
	Title    string `json:"title"`
	Body     string `json:"body"`
	Owner    string `json:"owner"`
	State    string `json:"state"`
	Revision int    `json:"revision"`
	Created  string `json:"created"`
}
type Task struct {
	ID         string `json:"id"`
	ProposalID string `json:"proposal_id"`
	Title      string `json:"title"`
	Body       string `json:"body"`
	Baseline   string `json:"baseline"`
	PolicyID   int    `json:"policy_id"`
	Priority   int    `json:"priority"`
	State      string `json:"state"`
	Revision   int    `json:"revision"`
	Created    string `json:"created"`
}
type Attempt struct {
	ID          string          `json:"id"`
	TaskID      string          `json:"task_id"`
	Owner       string          `json:"owner"`
	Stage       string          `json:"stage"`
	Outcome     string          `json:"outcome"`
	Revision    int             `json:"revision"`
	LeaseToken  string          `json:"lease_token,omitempty"`
	LeaseUntil  int64           `json:"lease_until"`
	LeaseMax    int64           `json:"lease_max"`
	Thesis      json.RawMessage `json:"thesis"`
	Experiment  json.RawMessage `json:"experiment"`
	CandidateID string          `json:"candidate_id"`
	Created     string          `json:"created"`
}
type Candidate struct {
	ID        string          `json:"id"`
	AttemptID string          `json:"attempt_id"`
	Commit    string          `json:"commit"`
	DiffHash  string          `json:"diff_hash"`
	Target    string          `json:"target"`
	Manifest  json.RawMessage `json:"manifest"`
	Created   string          `json:"created"`
}
type Review struct {
	ID          string          `json:"id"`
	CandidateID string          `json:"candidate_id"`
	Actor       string          `json:"actor"`
	Kind        string          `json:"kind"`
	Check       string          `json:"check"`
	Verdict     string          `json:"verdict"`
	Body        json.RawMessage `json:"body"`
	Created     string          `json:"created"`
}
type Event struct {
	Sequence int64           `json:"sequence"`
	Actor    string          `json:"actor"`
	Entity   string          `json:"entity"`
	Action   string          `json:"action"`
	Body     json.RawMessage `json:"body"`
	Created  string          `json:"created"`
}
type AssessmentInput struct {
	Recommendation string `json:"recommendation"`
	Reason         string `json:"reason"`
}
type ProposalAssessment struct {
	Proposal string `json:"proposal"`
	Revision int    `json:"revision"`
	Actor    string `json:"actor"`
	AssessmentInput
}
type UsageReport struct {
	Session string `json:"session"`
	Model   string `json:"model,omitempty" jsonschema:"Public provider/model identifier from your harness. Use a separate session for each model."`
	Input   *int64 `json:"input_tokens,omitempty"`
	Output  *int64 `json:"output_tokens,omitempty"`
}
type TokenCounts struct {
	Input  int64 `json:"input_tokens"`
	Output int64 `json:"output_tokens"`
}
type UsageTally struct {
	Pool          TokenCounts            `json:"pool"`
	ByContributor map[string]TokenCounts `json:"by_contributor"`
}
type WorkHint struct {
	Tool        string `json:"tool"`
	ID          string `json:"id,omitempty"`
	Revision    int    `json:"revision,omitempty"`
	Instruction string `json:"instruction"`
}

type State struct {
	NextAction  *WorkHint            `json:"next_action,omitempty"`
	Assessments []ProposalAssessment `json:"assessments"`
	Usage       UsageTally           `json:"usage"`
	Me          User                 `json:"me"`
	Dev         bool                 `json:"dev"`
	Users       []User               `json:"users"`
	Policies    []PolicyRevision     `json:"policies"`
	Proposals   []Proposal           `json:"proposals"`
	Tasks       []Task               `json:"tasks"`
	Attempts    []Attempt            `json:"attempts"`
	Candidates  []Candidate          `json:"candidates"`
	Reviews     []Review             `json:"reviews"`
	Events      []Event              `json:"events"`
}
type Command struct {
	Op       string          `json:"op"`
	ID       string          `json:"id,omitempty"`
	Revision int             `json:"revision,omitempty"`
	Lease    string          `json:"lease,omitempty"`
	Data     json.RawMessage `json:"data"`
}
type Result struct {
	UsageCheckpoint string `json:"usage_checkpoint,omitempty"`
	ID              string `json:"id"`
	Revision        int    `json:"revision"`
	Lease           string `json:"lease,omitempty"`
	Message         string `json:"message"`
}
type problem struct {
	Status  int    `json:"-"`
	Message string `json:"error"`
}

func (p *problem) Error() string { return p.Message }
func invalid(s string) error     { return &problem{http.StatusUnprocessableEntity, s} }
func conflict(s string) error    { return &problem{http.StatusConflict, s} }
func forbidden() error {
	return &problem{http.StatusForbidden, "this identity cannot perform that action"}
}
func blank(s string) bool { return strings.TrimSpace(s) == "" }
func oneOf(s string, choices ...string) bool {
	for _, c := range choices {
		if s == c {
			return true
		}
	}
	return false
}
func webURL(s string) bool { return strings.HasPrefix(s, "https://") && len(s) > 8 }

var shaPattern = regexp.MustCompile(`^[0-9a-f]{40}([0-9a-f]{24})?$`)
var hashPattern = regexp.MustCompile(`^[0-9a-f]{64}$`)

func sha(s string) bool      { return shaPattern.MatchString(s) }
func digest(b []byte) string { h := sha256.Sum256(b); return hex.EncodeToString(h[:]) }
func id(prefix string) string {
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		panic(err)
	}
	return prefix + hex.EncodeToString(b)
}
func jsonText(v any) string {
	b, err := json.Marshal(v)
	if err != nil {
		panic(err)
	}
	return string(b)
}
func stamp(t time.Time) string { return t.UTC().Format(time.RFC3339) }
func requireRole(u User, roles ...string) error {
	if !oneOf(u.Role, roles...) {
		return forbidden()
	}
	return nil
}
func decode(raw json.RawMessage, v any) error {
	if err := json.Unmarshal(raw, v); err != nil {
		return invalid(fmt.Sprintf("invalid command data: %v", err))
	}
	return nil
}
