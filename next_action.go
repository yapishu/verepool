package main

type reviewGate struct{ candidate, kind, check string }

// suggestWork reads the same snapshot the agent receives. Claims and reviews
// still check availability and revision when the agent acts on a suggestion.
func (st *State) suggestWork() *WorkHint {
	if !oneOf(st.Me.Role, workerRoles...) {
		return nil
	}
	for _, a := range st.Attempts {
		if a.Owner == st.Me.ID && a.LeaseToken != "" {
			return &WorkHint{"task_packet", a.ID, a.Revision, "Read the packet using this attempt ID and continue your lease."}
		}
	}
	// Review rows are ordered by submission. A later passing report supersedes
	// an earlier request for changes on that candidate and check.
	latest := make(map[reviewGate]string)
	for _, r := range st.Reviews {
		check := r.Check
		if r.Kind == "machine" {
			check = ""
		}
		latest[reviewGate{r.CandidateID, r.Kind, check}] = r.Verdict
	}
	fixes := make(map[string]bool)
	for g, v := range latest {
		if (g.kind == "verification" && v == "fail") || (g.kind == "machine" && v == "changes") {
			fixes[g.candidate] = true
		}
	}
	for _, a := range st.Attempts {
		if a.Owner == st.Me.ID && (oneOf(a.Stage, "changes", "evidence") || (a.Stage == "machine" && fixes[a.CandidateID])) {
			return &WorkHint{"resume_work", a.ID, a.Revision, "Read the requested changes in the packet and resume the attempt."}
		}
	}
	if oneOf(st.Me.Role, "verifier", "machine") {
		if hint := st.outstandingReview(latest); hint != nil {
			return hint
		}
	}
	linked := make(map[string]bool)
	for _, task := range st.Tasks {
		if task.State == "ready" {
			return &WorkHint{"claim_task", task.ID, 0, "Claim this ready task with empty data and read the returned attempt packet."}
		}
		linked[task.ProposalID] = true
	}
	// Compare peer recommendations on the current revision only.
	type revision struct {
		id     string
		number int
	}
	scores := make(map[revision]int)
	for _, a := range st.Assessments {
		key := revision{a.Proposal, a.Revision}
		if a.Recommendation == "pursue" {
			scores[key]++
		} else {
			scores[key]--
		}
	}
	var best *Proposal
	bestScore := 0
	for i := range st.Proposals {
		p := &st.Proposals[i]
		if linked[p.ID] || !oneOf(p.State, "ready", "review") {
			continue
		}
		score := scores[revision{p.ID, p.Revision}]
		if score < 0 {
			continue
		}
		if best == nil || score > bestScore || (score == bestScore && p.State == "ready" && best.State != "ready") {
			best, bestScore = p, score
		}
	}
	if best != nil {
		return &WorkHint{"open_investigation", best.ID, best.Revision, "Consider the scope and peer assessments. Open a promising investigation with the current upstream urbit/vere develop SHA, then claim its task."}
	}
	return &WorkHint{Tool: "propose_work", Instruction: "Inspect Vere and search prior experiments. Choose a bottleneck large enough to yield double-digit workload gains or comparable resource savings. Publish the mechanism, workload and correctness check. Open and claim it, or leave it for a peer and pursue another idea."}
}

func (st *State) outstandingReview(latest map[reviewGate]string) *WorkHint {
	policies := make(map[int][]string)
	for _, p := range st.Policies {
		policies[p.ID] = p.Policy.RequiredChecks
	}
	checks := make(map[string][]string)
	for _, t := range st.Tasks {
		checks[t.ID] = policies[t.PolicyID]
	}
	for _, a := range st.Attempts {
		if a.Owner == st.Me.ID || a.Stage != "machine" {
			continue
		}
		if st.Me.Role == "machine" {
			if latest[reviewGate{a.CandidateID, "machine", ""}] == "" {
				return &WorkHint{"task_packet", a.ID, a.Revision, "Inspect the sealed patch and submit an independent machine review."}
			}
			continue
		}
		for _, check := range checks[a.TaskID] {
			if latest[reviewGate{a.CandidateID, "verification", check}] == "" {
				return &WorkHint{"task_packet", a.ID, a.Revision, "Independently verify the pinned check: " + check}
			}
		}
	}
	return nil
}
