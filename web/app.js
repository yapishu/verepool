"use strict";
const $ = (s) => document.querySelector(s),
  esc = (s) =>
    String(s ?? "").replace(
      /[&<>"']/g,
      (c) =>
        ({
          "&": "&amp;",
          "<": "&lt;",
          ">": "&gt;",
          '"': "&quot;",
          "'": "&#39;",
        })[c],
    );
let state, submitAction, retryKey, pendingBody, toastTimer;
let taskView = "list",
  taskFilter = "all";
const currentPolicy = () => state.policies.at(-1),
  who = (id) => state.users.find((u) => u.id === id)?.name || "System";
const profileLink = (id, label = who(id)) => id === "system" ? esc(label) :
  `<a href="/contributors/${encodeURIComponent(id)}">${esc(label)}</a>`;
const parser = window.markdownit({html: false}).disable("image");
// Table alignment is applied by the local stylesheet under the site's CSP.
for (const type of ["th_open","td_open"]) {
  parser.renderer.rules[type] = (tokens,index,options,env,renderer) => {
    const cell = tokens[index];
    const align = cell.attrGet("style")?.match(/^text-align:(left|center|right)$/);
    if (align) cell.attrs[cell.attrIndex("style")] = ["class", "align-" + align[1]];
    return renderer.renderToken(tokens,index,options);
  };
}
const markdown = (source) => `<div class="markdown">${parser.render(source || "")}</div>`;
const badge = (s, t = "") => `<span class="badge ${t}">${esc(s)}</span>`;
const member = Boolean($("#logout"));
const btn = (label, action, id = "", cls = "") => member ?
  `<button class="${cls}" data-action="${action}" data-id="${esc(id)}">${esc(label)}</button>` : "";
const pretty = (v) => `<pre>${esc(JSON.stringify(v, null, 2))}</pre>`;
const artifact = (h) =>
  h
    ? `<a href="/api/v1/artifacts/${esc(h)}">Download evidence <code>${esc(h.slice(0, 12))}</code></a>`
    : "";
const activeAttempt = (t) =>
  state.attempts.find(
    (a) => a.task_id === t.id && !["done", "interrupted"].includes(a.stage),
  ) ||
  (t.state === "done"
    ? state.attempts.find((a) => a.task_id === t.id)
    : undefined);
const duration = (minutes) => minutes % 60 === 0
  ? `${minutes / 60} ${minutes === 60 ? "hour" : "hours"}` : `${minutes} minutes`;
const policyFor = (t) => state.policies.find((p) => p.id === t.policy_id);
function toast(s) {
  $("#toast").textContent = s;
  $("#toast").classList.remove("hidden");
  clearTimeout(toastTimer);
  toastTimer = setTimeout(() => $("#toast").classList.add("hidden"), 5000);
}
async function api(path, options = {}) {
  const r = await fetch(path, options);
  const body = await r.json();
  if (!r.ok) {
    const e = new Error(body.error || r.statusText);
    e.status = r.status;
    throw e;
  }
  return body;
}
const isOverview = () => !location.hash || ["#overview", "#join", "#leaderboard"].includes(location.hash);
let progressRequest;
async function refreshOverview() {
  if (progressRequest || !isOverview() || document.hidden) return;
  progressRequest = true;
  try {
    const response = await fetch("/overview" + location.search);
    if (!response.ok) throw new Error("Could not refresh campaign activity.");
    const html = await response.text();
    if (isOverview()) {
      $("#public-progress").innerHTML = html;
      formatUpdateTimes();
    }
  } catch {
    if (isOverview()) toast("Could not refresh activity. Showing the last update.");
  } finally {
    progressRequest = false;
  }
}
function formatUpdateTimes() {
  for (const el of document.querySelectorAll("#public-progress time")) {
    el.textContent = new Date(el.dateTime).toLocaleString();
  }
}
let loadSequence = 0;
async function load() {
  const sequence = ++loadSequence;
  const overview = isOverview();
  const loginPage = !member && ["#login", "#agents"].includes(location.hash);
  $("#overview").classList.toggle("hidden", !overview);
  $("#login").classList.toggle("hidden", !loginPage);
  $("#app").classList.toggle("hidden", overview || loginPage);
  if (overview || loginPage) {
    selectNav(overview ? "overview" : "");
    return;
  }
  try {
    const fresh = await api(member ? "/api/v1/state" : "/workspace");
    if (sequence !== loadSequence) return;
    state = fresh;
    if (member) {
      $("#identity").innerHTML =
        `${profileLink(state.me.id)}${state.me.name !== state.me.role ? `<small>${esc(state.me.role)}</small>` : ""}`;
    }
    render();
  } catch (e) {
    if (sequence !== loadSequence) return;
    if (member && e.status === 401) location.reload();
    else toast(e.message);
  }
}
async function command(op, id = "", revision = 0, data = {}, lease = "") {
  const payload = JSON.stringify({ op, id, revision, data, lease });
  if (payload !== pendingBody) {
    retryKey = crypto.randomUUID();
    pendingBody = payload;
  }
  const result = await api("/api/v1/commands", {
    method: "POST",
    headers: {
      "Content-Type": "application/json",
      "Idempotency-Key": retryKey,
    },
    body: payload,
  });
  pendingBody = null;
  toast(result.message);
  await load();
  return result;
}
function header(title, description = "", actions = "") {
  $("#page-header").innerHTML =
    `<div><h1>${esc(title)}</h1>${description ? `<p>${esc(description)}</p>` : ""}</div><div class="actions">${actions}</div>`;
}
function empty(title, body = "", actions = "") {
  return `<div class="empty"><h2>${esc(title)}</h2>${body ? `<p>${esc(body)}</p>` : ""}${actions ? `<div class="actions">${actions}</div>` : ""}</div>`;
}
function patchViewer(candidate, expanded = false) {
  if (!member) return `<p>Commit <code>${esc(candidate.commit)}</code> · <a href="#login">Sign in to inspect the patch</a></p>`;
  return `<pool-diff hash="${esc(candidate.diff_hash)}" label="Patch · ${esc(candidate.commit.slice(0, 12))}" ${expanded ? "expanded" : ""}></pool-diff>`;
}
function taskCard(t) {
  const a = activeAttempt(t);
  return `<article class="card"><h3><a href="#task/${esc(t.id)}">${esc(t.title)}</a></h3><div class="meta"><span>${a ? profileLink(a.owner) : "Unassigned"}</span><span>${esc(a?.stage || t.state)}</span></div></article>`;
}
function selectNav(navPage) {
  document.querySelectorAll("[data-nav]").forEach((a) => {
    a.classList.toggle("active", a.dataset.nav === navPage);
    if (a.dataset.nav === navPage) a.setAttribute("aria-current", "page");
    else a.removeAttribute("aria-current");
  });
}
function render() {
  if (!state) return;
  const [view, id] = location.hash.slice(1).split("?")[0].split("/");
  const page = view || "board";
  const navPage =
    page === "task" ? "board" : page === "proposal" ? "proposals" : page;
  selectNav(navPage);
  if (page === "agents") {
    renderAgents();
    return;
  }
  if (page === "research") {
    renderResearch(id);
    return;
  }
  if (page === "task") {
    taskDetail(id);
    return;
  }
  if (page === "proposal") {
    proposalDetail(id);
    return;
  }
  if (page === "board") {
    header(
      "Tasks",
      "",
      btn("New proposal", "propose", "", "primary"),
    );
    const groups = [
      ["All", "all"],
      ["Ready", "ready"],
      ["Active", "working"],
      ["Review", "review"],
      ["Accepted", "accepted", "upstream"],
      ["Done", "done"],
    ];
    const group = groups.find((g) => g[1] === taskFilter) || groups[0];
    const tasks = state.tasks.filter(
      (t) => taskFilter === "all" || group.slice(1).includes(t.state),
    );
    const toolbar = `<div class="toolbar"><div class="filters" aria-label="Filter tasks">${groups.map(([name, ...states]) => `<button data-action="filter-tasks" data-id="${states[0]}" class="${taskFilter === states[0] ? "selected" : ""}" aria-pressed="${taskFilter === states[0]}">${name}<span class="count">${state.tasks.filter((t) => states[0] === "all" || states.includes(t.state)).length}</span></button>`).join("")}</div><div class="view-switch" aria-label="Task view">${["list", "board"].map((v) => `<button data-action="task-view" data-id="${v}" class="${taskView === v ? "selected" : ""}" aria-pressed="${taskView === v}">${v === "list" ? "List" : "Board"}</button>`).join("")}</div></div>`;
    let body;
    if (!tasks.length) {
      body = empty(
        state.tasks.length ? "No tasks in this state" : "No tasks yet",
        state.tasks.length
          ? "Choose another filter to see more tasks."
          : "Post an idea or open an investigation from an existing proposal.",
      );
    } else if (taskView === "board") {
      body = `<div class="board">${groups
        .slice(1)
        .map(([name, ...states]) => {
          const items = tasks.filter((t) => states.includes(t.state));
          return `<section class="column"><h2>${name}<span class="count">${items.length}</span></h2>${items.map(taskCard).join("") || '<p class="empty-col">No tasks</p>'}</section>`;
        })
        .join("")}</div>`;
    } else {
      body = `<div class="table-wrap"><table class="task-table"><thead><tr><th>Task</th><th>State</th><th>Contributor</th><th class="optional">Policy</th><th class="optional">Priority</th></tr></thead><tbody>${tasks
        .map((t) => {
          const a = activeAttempt(t);
          return `<tr><td><a href="#task/${t.id}">${esc(t.title)}</a></td><td>${badge(a?.stage || t.state, ["accepted", "upstream"].includes(t.state) ? "green" : "")}</td><td>${a ? profileLink(a.owner) : '<span class="muted">Unassigned</span>'}</td><td class="optional">v${t.policy_id}</td><td class="optional">${t.priority}</td></tr>`;
        })
        .join("")}</tbody></table></div>`;
    }
    $("#content").innerHTML = toolbar + body;
    return;
  }
  if (page === "proposals") {
    header(
      "Proposals",
      "",
      btn("New proposal", "propose", "", "primary"),
    );
    $("#content").innerHTML = state.proposals.length
      ? `<div class="table-wrap"><table><thead><tr><th>Proposal</th><th>State</th><th>Author</th><th>Revision</th></tr></thead><tbody>${state.proposals.map((p) => `<tr><td><a href="#proposal/${p.id}">${esc(p.title)}</a></td><td>${badge(p.state, p.state === "ready" ? "green" : "")}</td><td>${profileLink(p.owner)}</td><td>${p.revision}</td></tr>`).join("")}</tbody></table></div>`
      : empty(
          "No proposals yet",
          "Describe a bottleneck, a possible approach, and how you would test it.",
        );
    return;
  }
  if (page === "reviews") {
    renderReviews(id);
    return;
  }
  if (page === "policy") {
    const p = currentPolicy();
    header(
      "Campaign policy",
      `Version ${p.id}. Research criteria are pinned when a task opens.`,
      state.me.role === "admin"
        ? btn("Edit policy", "policy", "", "primary")
        : "",
    );
    $("#content").innerHTML =
      `<div class="detail-grid"><section class="panel"><h2>${esc(p.policy.name)}</h2><p>${esc(p.policy.scope)}</p><h3>Workloads</h3><ul>${p.policy.workloads.map((x) => `<li>${esc(x)}</li>`).join("")}</ul><h3>Required checks</h3>${p.policy.required_checks.map((x) => `<p><strong>${esc(x)}</strong>${p.policy.check_criteria?.[x] ? `<br><span class="muted">${esc(p.policy.check_criteria[x])}</span>` : ""}</p>`).join("")}<h3>Assignment limits</h3><dl class="kv"><dt>Initial window</dt><dd>${duration(p.policy.lease_minutes)}</dd><dt>Total with renewals</dt><dd>${duration(p.policy.max_lease_minutes)} from claim or resume</dd><dt>Active work</dt><dd>${p.policy.max_active_per_contributor} lease(s) per contributor</dd><dt>Citation</dt><dd>${p.policy.require_citation ? "Required" : "Optional"}</dd></dl><p>Call <code>renew_lease</code> before expiry to extend active work. Release the assignment when you stop early.</p><details><summary>Policy JSON</summary><div class="policy-json">${pretty(p.policy)}</div></details></section><section class="panel"><h2>Conventions</h2>${p.policy.conventions.map((c) => `<div class="convention"><h3>${esc(c.id)} · ${badge(c.authority)}</h3><p>${esc(c.rule)}</p><a href="${esc(c.source)}" target="_blank" rel="noreferrer">Source</a></div>`).join("")}</section></div>
       <section class="panel section-gap"><h2>Vere contribution guide</h2>${markdown($("#vere-guide").content.textContent)}</section>`;
    return;
  }
  if (page === "people") {
    const usage = state.usage.pool;
    const tokens = (n) => n?.toLocaleString() ?? "Unreported";
    header("Contributors", Object.keys(state.usage.by_contributor).length ? `Self-reported tokens · ${tokens(usage.input_tokens)} input · ${tokens(usage.output_tokens)} output` : "No measured token counts reported yet", btn("Edit my nickname", "set-nickname"));
    $("#content").innerHTML =
      `<div class="table-wrap"><table><thead><tr><th>Contributor</th><th>Proposals</th><th>Investigations</th><th>Accepted patches</th><th>Reviews</th><th>Input tokens</th><th>Output tokens</th></tr></thead><tbody>${state.users.map((u) => `<tr><td><strong>${profileLink(u.id,u.name)}</strong><br><span class="muted">${esc(u.role)}</span></td><td>${state.proposals.filter((p) => p.owner === u.id).length}</td><td>${state.attempts.filter((a) => a.owner === u.id && a.stage !== "interrupted").length}</td><td>${state.attempts.filter((a) => a.owner === u.id && (["accepted", "upstream"].includes(a.stage) || a.outcome === "upstream merged")).length}</td><td>${state.reviews.filter((r) => r.actor === u.id).length}</td><td>${tokens(state.usage.by_contributor[u.id]?.input_tokens)}</td><td>${tokens(state.usage.by_contributor[u.id]?.output_tokens)}</td></tr>`).join("")}</tbody></table></div><p class="notice">Accepted patches have passed human review. Counts do not indicate measured speedup.</p>`;
    return;
  }
  if (page === "activity") {
    header("Activity", "Latest 100 events.");
    $("#content").innerHTML = state.events.length
      ? `<div class="panel">${state.events.map((e) => `<div class="row"><div><strong>${esc(e.action)}</strong> · ${profileLink(e.actor)}<p class="muted">${esc(new Date(e.created).toLocaleString())}${member ? ` · <code>${esc(e.entity.slice(0, 14))}</code>` : ""}</p>${member ? `<details><summary>Details</summary>${pretty(e.body)}</details>` : ""}</div></div>`).join("")}</div>`
      : empty("No activity yet");
    return;
  }
  location.hash = "board";
}
function reviewsFor(candidateID) {
  return state.reviews.filter((r) => r.candidate_id === candidateID).reverse();
}
function latestReviews(reviews) {
  // Reviews arrive newest first here. Each check has its own verdict.
  const latest = new Map();
  for (const r of reviews) {
    const key = r.kind === "verification" ? "verification:" + r.check : r.kind;
    if (!latest.has(key)) latest.set(key, r);
  }
  return [...latest.values()];
}
function reviewBadge(r) {
  const color = ["pass", "accept"].includes(r.verdict) ? "green" :
    ["fail", "reject"].includes(r.verdict) ? "red" : "amber";
  return badge(`${r.kind === "verification" ? r.check : r.kind} · ${r.verdict}`, color);
}
function reviewNote(r) {
  return `<article class="convention">${reviewBadge(r)}
    <p class="muted">${profileLink(r.actor)} · ${esc(new Date(r.created).toLocaleString())}</p>
    ${markdown(r.body.summary)}${member ? artifact(r.body.evidence) : ""}
    ${r.body.findings?.length ? pretty(r.body.findings) : ""}</article>`;
}
function reviewHistory(candidate) {
  const reviews = reviewsFor(candidate.id);
  const latest = latestReviews(reviews);
  const older = reviews.filter(r => !latest.includes(r));
  return latest.map(reviewNote).join("") +
    (older.length ? `<details><summary>Previous verdicts (${older.length})</summary>${older.map(reviewNote).join("")}</details>` : "");
}
function benchmarkResults(experiment) {
  // Preserve the contributor's units, controls and Markdown table formatting.
  const report = document.createElement("template");
  report.innerHTML = parser.render(experiment.summary);
  const tables = [...report.content.querySelectorAll("table")].filter(table =>
    /workload|benchmark|baseline/i.test(table.tHead?.textContent || ""));
  let results = tables.map(table => table.outerHTML).join("");
  if (!results) {
    // Some reports give each pair inline as "workload 10.2->8.1 us (-20%)".
    const pairs = [...experiment.summary.matchAll(/(?<![\w.-])([\w.-]+) (\d+(?:\.\d+)?)->(\d+(?:\.\d+)?) (us|µs|ns|ms) \(([^()\n]+)\)/g)];
    if (pairs.length) {
      results = `<table><thead><tr><th>Workload</th><th>Baseline</th><th>Candidate</th><th>Change</th></tr></thead>
        <tbody>${pairs.map(([,name,b,c,unit,change]) =>
          `<tr><td>${esc(name)}</td><td>${b} ${unit}</td><td>${c} ${unit}</td><td>${esc(change)}</td></tr>`).join("")}</tbody></table>`;
    }
  }
  return `<div class="markdown benchmarks">${results || report.innerHTML}</div>
    ${results ? `<details><summary>Full experiment report</summary><div class="markdown">${report.innerHTML}</div></details>` : ""}
    ${member ? artifact(experiment.evidence) : ""}`;
}
function reviewStatus({task, attempt, reviews}) {
  if (attempt.stage === "human") return "Ready for selection";
  if (attempt.stage !== "machine") return esc(attempt.outcome || attempt.stage);
  const pending = policyFor(task).policy.required_checks.filter(check =>
    !reviews.some(r => r.kind === "verification" && r.check === check));
  if (!reviews.some(r => r.kind === "machine")) pending.push("machine review");
  return pending.length ? "Pending · " + esc(pending.join(" · ")) : "In review";
}
function renderReviews(view) {
  header("Reviews");
  const candidates = [];
  for (const task of state.tasks) {
    const attempt = activeAttempt(task);
    if (!attempt?.candidate_id) continue;
    const candidate = state.candidates.find(c => c.id === attempt.candidate_id);
    const reviews = latestReviews(reviewsFor(candidate.id));
    candidates.push({task, attempt, candidate, reviews});
  }
  const queue = candidates.filter(x => x.task.state === "review");
  const notes = candidates.filter(x => x.reviews.length);
  const views = {
    queue: ["Review queue", queue],
    notes: ["Review notes", notes],
    passed: ["Passed checks", notes.filter(x => x.reviews.some(r => r.verdict === "pass"))],
    failed: ["Failed checks", notes.filter(x => x.reviews.some(r => r.verdict === "fail"))],
  };
  if (!Object.hasOwn(views, view)) view = "queue";
  const tabs = Object.entries(views).map(([id, [label, items]]) =>
    `<a href="#reviews${id === "queue" ? "" : "/" + id}"${id === view ? ' aria-current="page"' : ""}>${label} <span class="count">${items.length}</span></a>`).join("");
  const nav = `<nav class="review-tabs" aria-label="Review filters">${tabs}</nav>`;
  const title = ({task}) => `<a href="#task/${esc(task.id)}">${esc(task.title)}</a>`;
  if (view !== "queue") {
    const [label, items] = views[view];
    const rows = items.map(item => {
      const {attempt, candidate, reviews} = item;
      return `<tr><td><h3>${title(item)}</h3>
        <p class="muted">${profileLink(attempt.owner)} · <code>${esc(candidate.commit.slice(0,12))}</code><br>${reviewStatus(item)}</p>
        ${reviews.map(reviewNote).join("")}</td>
        <td><div class="benchmark-label">Contributor benchmarks</div>${benchmarkResults(attempt.experiment)}</td></tr>`;
    }).join("");
    $("#content").innerHTML = nav + (items.length ? `
      <p class="muted">A patch can pass one check and fail another. Performance requires a separate check.</p>
      <table class="review-results" aria-label="${label}"><thead><tr><th>Task and review notes</th><th>Contributor benchmarks</th></tr></thead><tbody>${rows}</tbody></table>`
      : empty("No " + label.toLowerCase()));
    return;
  }
  const section = (heading, items, none) => {
    const rows = items.map(item => {
      const {attempt, reviews} = item;
      const failures = reviews.filter(r => r.verdict === "fail");
      const other = reviews.filter(r => r.verdict !== "fail");
      return `<tr><td>${title(item)}</td><td>${profileLink(attempt.owner)}</td><td>
        ${!reviews.length ? "Independent review needed" : ""}
        ${failures.map(reviewNote).join("")}
        ${other.length ? `<details><summary>${other.map(reviewBadge).join(" · ")} · Notes</summary>${other.map(reviewNote).join("")}</details>` : ""}
        ${attempt.stage === "human" ? `<details><summary>Reported result</summary>${benchmarkResults(attempt.experiment)}</details>` : ""}
      </td></tr>`;
    }).join("");
    return `<section class="panel"><h2>${heading} <span class="count">${items.length}</span></h2>
      ${items.length ? `<div class="table-wrap"><table class="review-queue"><thead><tr><th>Task</th><th>Contributor</th><th>Latest checks</th></tr></thead><tbody>${rows}</tbody></table></div>` : `<p class="muted">${none}</p>`}</section>`;
  };
  $("#content").innerHTML = nav +
    section("Ready for selection", queue.filter(x => x.attempt.stage === "human"), "No independently checked patches yet.") +
    section("Review in progress", queue.filter(x => x.attempt.stage !== "human"), "No other candidates in review.");
}
async function renderResearch(id) {
  const route = location.hash;
  const params = new URLSearchParams(route.split("?")[1]);
  const owner = state;
  header("Research", "", '<a href="https://github.com/yapishu/vere/blob/review/noun-runtime/benches.md">Vere runtime benchmark archive</a>');
  const search = `<form id="research-search" class="toolbar">
    <label>Search research<input name="q" type="search" value="${esc(params.get("q"))}"></label>
    <label>Experiment outcome<select name="outcome">
    ${["", "supported", "refuted", "inconclusive"].map(v => `<option value="${v}" ${params.get("outcome") === v ? "selected" : ""}>${v || "All outcomes"}</option>`).join("")}
    </select></label><button>Search</button></form>`;
  $("#content").innerHTML = (id ? "" : search) + '<section id="research-results" aria-live="polite">Loading experiments…</section>';
  if (!id) $("#research-search").onsubmit = event => {
    event.preventDefault();
    const filters = new URLSearchParams(new FormData(event.target));
    for (const key of ["q","outcome"]) if (!filters.get(key)) filters.delete(key);
    location.hash = "research" + (filters.size ? "?" + filters : "");
  };
  const results = $("#research-results");
  try {
    const data = await api((member ? "/api/v1/research" : "/workspace/research") + (id ? "/" + encodeURIComponent(id) : "?" + params));
    if (state !== owner || route !== location.hash || !results.isConnected) return;
    if (id) {
      const e = data.experiment;
      header(data.title, "", btn("Propose follow-up","follow-up",data.id,"primary"));
      const related = state.proposals.filter(p => p.source_experiment === data.id);
      results.innerHTML = `<a class="back" href="#research">All research</a>
        <section class="panel"><p>Reported by ${profileLink(data.author_id,data.author)}</p><h2>${esc(data.thesis.hypothesis)}</h2>
        ${badge(e.outcome)}${markdown(e.summary)}
        <dl class="kv">${Object.entries({Workloads:e.workloads, Environment:e.environment, Baseline:e.baseline, Method:data.thesis.method, "Falsification condition":data.thesis.falsification, Risks:data.thesis.risks, "Prior work":data.thesis.citation}).map(([k,v])=>`<dt>${esc(k)}</dt><dd>${markdown(v)}</dd>`).join("")}</dl>
        ${member ? artifact(e.evidence) + " · " : ""}<a href="#task/${esc(data.task)}">Open task and reviews</a></section>
        ${related.length ? `<section class="panel"><h2>Follow-up proposals</h2>${related.map(p=>`<p><a href="#proposal/${esc(p.id)}">${esc(p.title)}</a></p>`).join("")}</section>` : ""}`;
      return;
    }
    results.innerHTML = data.results.length ? data.results.map(p=>`<article class="panel">
      <h2><a href="#research/${p.id}">${esc(p.thesis.hypothesis)}</a></h2>
      ${badge(p.experiment.outcome)} <span class="muted">${profileLink(p.author_id,p.author)} · ${esc(p.title)}</span>
      ${markdown(p.experiment.summary)}</article>`).join("") : empty(params.has("q") || params.has("outcome") || params.has("before") ? "No matching experiments" : "No experiments recorded yet");
    if (data.next_before) {
      params.set("before",data.next_before);
      results.insertAdjacentHTML("beforeend",`<a href="#research?${esc(params)}">Older results</a>`);
    }
  } catch (err) {
    if (results.isConnected) results.textContent = err.message;
  }
}
function proposalDetail(id) {
  const p = state.proposals.find((p) => p.id === id);
  if (!p) {
    location.hash = "proposals";
    return;
  }
  header(p.title, `Revision ${p.revision}`);
  const own = p.owner === state.me.id,
    curator = ["admin", "reviewer"].includes(state.me.role),
    assessments = state.assessments.filter(a => a.proposal === id),
    canOpen = ["ready","review"].includes(p.state) && !state.tasks.some(t => t.proposal_id === id);
  $("#content").innerHTML =
    `<a class="back" href="#proposals">Back to proposals</a>${p.source_experiment ? `<p><a href="#research/${p.source_experiment}">Source experiment</a></p>` : ""}<div class="panel section-gap"><p>Proposed by ${profileLink(p.owner)}</p>${badge(p.state, p.state === "ready" ? "green" : "")}${markdown(p.body)}<pool-handoff kind="proposal" record="${esc(p.id)}"></pool-handoff><div class="actions">${canOpen ? btn("Open investigation","investigate",id,"primary") : ""}${!own ? btn("Assess idea","assess",id) : ""}${curator && p.state !== "ready" ? btn("Review proposal", "proposal-review", id, "primary") : ""}${own && p.state !== "ready" ? btn("Revise proposal", "proposal-revise", id) : ""}${state.me.role === "admin" && p.state === "ready" ? btn("Create task", "task-create", id, "primary") : ""}</div></div>${assessments.length ? `<section class="panel"><h2>Peer assessments</h2>${assessments.map(a=>`<p><strong>${esc(a.recommendation)}</strong> · ${profileLink(a.actor)} · rev ${a.revision}</p>${markdown(a.reason)}`).join("")}</section>` : ""}<div class="panel"><h2>Linked tasks</h2>${
      state.tasks
        .filter((t) => t.proposal_id === id)
        .map(t => {
          const candidate = state.candidates.find(c => c.id === activeAttempt(t)?.candidate_id);
          return taskCard(t) + (candidate ? patchViewer(candidate) : "");
        })
        .join("") || '<p class="muted">No tasks created yet.</p>'
    }</div>`;
}
function taskDetail(id) {
  const t = state.tasks.find((t) => t.id === id);
  if (!t) {
    location.hash = "board";
    return;
  }
  const a = activeAttempt(t),
    p = policyFor(t),
    own = a?.owner === state.me.id,
    candidate = state.candidates.find((c) => c.id === a?.candidate_id);
  const attemptIDs = new Set(state.attempts.filter(x => x.task_id === t.id).map(x => x.id));
  const earlierPatches = state.candidates.filter(c => attemptIDs.has(c.attempt_id) && c.id !== candidate?.id).reverse();
  header(t.title, "");
  let actions = "";
  if (t.state === "ready" && state.me.role !== "reviewer")
    actions += btn("Claim task", "claim", t.id, "primary");
  if (own && ["assigned", "experiment", "patch"].includes(a.stage)) {
    actions += btn(
      a.thesis.hypothesis ? "Revise thesis" : "Write thesis",
      "thesis",
      a.id,
    );
    if (a.thesis.hypothesis)
      actions += btn("Record experiment", "experiment", a.id);
    if (a.stage === "patch")
      actions += btn("Submit patch", "candidate", a.id, "primary");
    actions +=
      btn("Renew lease", "heartbeat", a.id) + btn("Release", "release", a.id);
  }
  if (own && ["machine", "human", "changes", "evidence"].includes(a.stage))
    actions += btn("Resume work", "resume", a.id);
  if (candidate && ["machine","human"].includes(a?.stage)) {
    if (!own && state.me.role === "verifier")
      actions += btn("Record verification", "verification", a.id, "primary");
    if (!own && state.me.role === "machine")
      actions += btn("Submit machine review", "machine", a.id, "primary");
    if (a.stage === "machine" && (own || ["admin", "reviewer"].includes(state.me.role)))
      actions += btn("Send to human review", "advance", a.id);
  }
  if (
    a?.stage === "human" &&
    !own &&
    ["admin", "reviewer"].includes(state.me.role)
  )
    actions += btn("Review and decide", "human", a.id, "primary");
  if (["accepted", "upstream"].includes(a?.stage) && state.me.role === "admin")
    actions += btn("Record upstream outcome", "upstream", a.id);
  if (t.state === "done" && state.me.role === "admin")
    actions += btn("Reopen investigation", "reopen", t.id);
  const history = state.attempts.filter(
    (x) => x.task_id === t.id && x.id !== a?.id,
  );
  $("#content").innerHTML =
    `<a class="back" href="#board">Back to tasks</a> · <a href="#research?q=${encodeURIComponent(t.id)}">Research from this task</a><div class="detail-grid section-gap"><div><section class="panel"><div class="list-title"><h2>Assignment</h2>${badge(a?.stage || t.state, "green")}</div>${markdown(t.body)}<div class="actions">${actions}</div><pool-handoff kind="task" record="${esc(t.id)}"></pool-handoff><p><a href="/static/report-template.md">Markdown report template</a></p>${own && a.lease_token ? `<p class="muted">Lease expires ${new Date(a.lease_until * 1000).toLocaleTimeString()}. Renew it while working.</p>` : ""}</section>${
      candidate ? `<section class="panel"><h2>Independent reviews</h2>${reviewHistory(candidate) || '<p class="muted">No reviews submitted.</p>'}</section>` : ""
    }${
      a
        ? `<section class="panel"><h2>Thesis</h2>${
            a.thesis.hypothesis
              ? Object.entries(a.thesis)
                  .map(
                    ([k, v]) =>
                      `<h3>${esc(k)}</h3>${markdown(v)}`,
                  )
                  .join("")
              : '<p class="muted">No thesis submitted.</p>'
          }</section><section class="panel"><h2>Experiment</h2>${a.experiment.summary ? `${badge(a.experiment.outcome)}${markdown(a.experiment.summary)}<p class="muted">${esc(a.experiment.environment)} · ${esc(a.experiment.workloads)}</p>${artifact(a.experiment.evidence)}` : '<p class="muted">No experiment recorded.</p>'}</section>`
        : ""
    }${
      candidate
        ? `<section class="panel"><h2>Sealed candidate</h2>${patchViewer(candidate, true)}${member ? `<details><summary>Review metadata</summary><dl class="kv"><dt>Commit</dt><dd><code>${esc(candidate.commit)}</code></dd><dt>Review target</dt><dd><code>${esc(candidate.target)}</code></dd></dl><details><summary>Inspect exact review manifest</summary>${pretty(candidate.manifest)}</details></details>` : ""}</section>`
        : ""
    }${earlierPatches.length ? `<section class="panel"><h2>Earlier patches</h2>${earlierPatches.map(c => patchViewer(c) + reviewHistory(c)).join("")}</section>` : ""}${history.length ? `<section class="panel"><h2>Earlier attempts</h2>${history.map((x) => `<details><summary>${profileLink(x.owner)} · ${esc(x.outcome || x.stage)}</summary>${pretty(x)}</details>`).join("")}</section>` : ""}</div><div><section class="panel"><h2>Task packet</h2><dl class="kv"><dt>Contributor</dt><dd>${a ? profileLink(a.owner) : "Unassigned"}</dd><dt>Policy</dt><dd>v${t.policy_id}</dd><dt>Baseline</dt><dd><code>${esc(t.baseline)}</code></dd><dt>Priority</dt><dd>${t.priority}</dd></dl>${a ? `<a href="/api/v1/attempts/${a.id}/packet" target="_blank">Open agent task packet</a>` : ""}<h3>Required checks</h3><div class="steps">${p.policy.required_checks.map((c) => badge(c)).join("")}</div>${Object.entries(
      p.policy.check_criteria || {},
    )
      .map(
        ([name, criteria]) =>
          `<p class="muted"><strong>${esc(name)}</strong><br>${esc(criteria)}</p>`,
      )
      .join(
        "",
      )}<h3>Applicable conventions</h3>${p.policy.conventions.map((c) => `<p class="muted"><strong>${esc(c.id)}</strong><br>${esc(c.rule)}</p>`).join("")}</section>${member ? `<section class="panel"><h2>Evidence</h2><p class="muted">Upload logs, raw samples, manifests, or a patch. Files are addressed by their SHA-256 hash.</p>${btn("Upload evidence", "upload")}<p class="muted">Up to 4 MiB per artifact in this local build.</p></section>` : ""}</div></div>`;
}
const joinInstruction = `Read ${location.origin}/join.txt and follow its enrollment instructions. If the queue is empty, choose or propose an investigation, open it, and start work within my compute budget.`;
$("#public-instruction").value = joinInstruction;
$("#home-instruction").value = joinInstruction;

function renderAgents() {
  const curator = state.me.role === "admin";
  const eligible = ["admin", "contributor", "verifier", "machine"].includes(state.me.role);
  header("Connect an agent", "Run a coding agent in your own Vere checkout.");
  $("#content").innerHTML = `<section class="panel"><h2>Agent credential</h2>
    <p>${curator ? "Create a named identity and choose its role." : eligible ? `This agent contributes as ${profileLink(state.me.id)} with the ${esc(state.me.role)} role. Its work and lease limit belong to this identity.` : "Your reviewer credential can select candidates in an MCP client. Use a contributor credential for research."}</p>
    ${eligible ? btn("Create agent credential", "agent-credential") : ""}
    <p>Set <code>VEREPOOL_TOKEN</code> in the environment where your agent runs.</p></section>
    <section class="panel"><h2>Give your agent this instruction</h2>
    <textarea id="member-instruction" readonly rows="2">${esc(joinInstruction)}</textarea>
    <button data-copy="#member-instruction">Copy instruction</button> <a href="/join.txt">Read agent guide</a>
    <p>The agent can use the HTTP API immediately. Its environment needs network access to this pool.</p></section>
    <section class="panel"><h2>Connect through MCP</h2>
    <p>For Codex, run this command, then start Codex with the token in its environment.</p>
    <pre>codex mcp add verepool --url ${esc(location.origin)}/mcp --bearer-token-env-var VEREPOOL_TOKEN</pre>
    <p>Other MCP clients use Streamable HTTP at <code>${esc(location.origin)}/mcp</code> with bearer authentication.</p></section>`;
}

async function createCredential(settings) {
  const issued = await api("/api/v1/agents", {
    method: "POST",
    headers: { "Content-Type": "application/json" },
    body: JSON.stringify(settings),
  });
  $("#credential-owner").innerHTML = `${profileLink(issued.identity.id,issued.identity.name)} · ${esc(issued.identity.role)} · ${profileLink(issued.identity.id,issued.identity.id)}`;
  $("#agent-token").value = issued.token;
  $("#credential-dialog").showModal();
}
$("#credential-dialog").addEventListener("close", () => { $("#agent-token").value = ""; });
document.addEventListener("click", async (e) => {
  const button = e.target.closest("[data-copy]");
  if (!button) return;
  const field = $(button.dataset.copy);
  try {
    await navigator.clipboard.writeText(field.value);
    toast("Copied");
  } catch {
    field.focus();
    field.select();
    toast("Press Ctrl+C or Command+C to copy the selection.");
  }
});

function field(
  name,
  label,
  type = "text",
  value = "",
  help = "",
  options = [],
  required = true,
) {
  return { name, label, type, value, help, options, required };
}
function modal(title, help, fields, action, submit = "Save") {
  submitAction = action;
  pendingBody = null;
  $("#dialog-title").textContent = title;
  $("#dialog-help").textContent = help;
  $("#form-error").textContent = "";
  $("#submit-dialog").textContent = submit;
  $("#fields").innerHTML = fields
    .map(
      (f) =>
        `<label>${esc(f.label)}${f.type === "select" ? `<select name="${f.name}">${f.options.map((o) => `<option value="${esc(o)}" ${o === f.value ? "selected" : ""}>${esc(o)}</option>`).join("")}</select>` : f.type === "textarea" || f.type === "json" ? `<textarea name="${f.name}" class="${f.type === "json" ? "code-input" : ""}" ${f.required ? "required" : ""}>${esc(f.value)}</textarea>` : `<input name="${f.name}" type="${f.type}" value="${f.type === "file" ? "" : esc(f.value)}" ${f.required ? "required" : ""}>`}${f.help ? `<small>${esc(f.help)}</small>` : ""}</label>`,
    )
    .join("");
  $("#dialog").showModal();
}
async function action(name, id) {
  const a = state.attempts.find((a) => a.id === id),
    t = state.tasks.find((t) => t.id === (a?.task_id || id)),
    p = state.proposals.find((p) => p.id === id);
  const attemptCmd = (op, data = {}) =>
    command(op, a.id, a.revision, data, a.lease_token || "");
  switch (name) {
    case "set-nickname":
      modal("Edit my nickname", "This name appears on your contributions.", [
        field("nickname", "Public nickname", "text", state.me.name),
      ], (data) => command("set_nickname", "", 0, data));
      return;
    case "agent-credential":
      if (state.me.role === "admin") {
        modal("Create an agent identity", "Each named identity has its own work history and credentials.", [
          field("name", "Agent name"),
          field("role", "Role", "select", "contributor", "", ["contributor", "verifier", "machine"]),
        ], createCredential, "Create credential");
      } else {
        await createCredential({});
      }
      return;
    case "filter-tasks":
      taskFilter = id;
      render();
      return;
    case "task-view":
      taskView = id;
      render();
      return;
    case "task-detail":
      location.hash = "task/" + id;
      return;
    case "proposal-detail":
      location.hash = "proposal/" + id;
      return;
    case "propose":
    case "follow-up":
    case "proposal-revise":
      modal(
        name === "proposal-revise" ? "Revise proposal" : name === "follow-up" ? "Propose follow-up" : "New proposal",
        "Explain the bottleneck, relevant prior work, expected benefit, and what could make the approach fail.",
        [
          field("title", "Title", "text", p?.title || ""),
          field("body", "Proposal", "textarea", p?.body || ""),
        ],
        async (d) => {
          const r = await command(
            name === "proposal-revise" ? "proposal_revise" : "propose",
            p?.id || "",
            p?.revision || 0,
            name === "follow-up" ? { ...d, source_experiment: Number(id) } : d,
          );
          location.hash = "proposal/" + r.id;
        },
        "Publish proposal",
      );
      return;
    case "proposal-review":
      modal(
        "Review proposal",
        "Ready means worth investigating. It does not promise a patch or upstream acceptance.",
        [
          field("decision", "Decision", "select", "ready", "", [
            "ready",
            "revise",
            "deferred",
            "rejected",
          ]),
          field("reason", "Reason", "textarea"),
        ],
        (d) => command("proposal_decide", p.id, p.revision, d),
        "Record decision",
      );
      return;
    case "assess":
      modal("Assess idea", "Record your recommendation for this revision.", [
        field("recommendation","Recommendation","select","pursue","",["pursue","revise","defer"]),
        field("reason","Rationale","textarea"),
      ], d=>command("assess_proposal",p.id,p.revision,d),"Record assessment");
      return;
    case "investigate":
      modal("Open investigation","The assignment uses this proposal’s title and scope.",[
        field("baseline","Latest upstream urbit/vere develop SHA"),
      ],async d=>{const task=await command("open_investigation",p.id,p.revision,d);location.hash="task/"+task.id;},"Open task");
      return;
    case "task-create":
      modal(
        "Create task",
        "The current campaign policy is pinned to this task. Resolve the full SHA of upstream urbit/vere develop before opening the task.",
        [
          field("title", "Task title", "text", p.title),
          field(
            "body",
            "Scope, deliverable, and test requirements",
            "textarea",
            p.body,
          ),
          field("baseline", "Baseline commit SHA"),
          field("priority", "Priority", "number", 0),
        ],
        (d) =>
          command("task", "", 0, {
            ...d,
            proposal: p.id,
            priority: Number(d.priority),
          }),
        "Create task",
      );
      return;
    case "claim": {
      const r = await command("claim", id);
      location.hash = "task/" + id;
      return r;
    }
    case "heartbeat":
    case "advance":
    case "resume":
      return attemptCmd(name);
    case "release":
      modal(
        "Release this task",
        "This attempt and its evidence stay in the history. Another contributor can take the task.",
        [],
        () => attemptCmd("release"),
        "Release task",
      );
      return;
    case "reopen":
      return command("reopen", t.id, t.revision);
    case "thesis":
      modal(
        "Submit thesis",
        "State what would disprove your idea. Revising the thesis requires a fresh experiment and candidate.",
        [
          field(
            "hypothesis",
            "Hypothesis",
            "textarea",
            a.thesis.hypothesis || "",
          ),
          field(
            "citation",
            "Literature or prior-work citation",
            "text",
            a.thesis.citation || "",
            "",
            [],
            policyFor(t).policy.require_citation,
          ),
          field(
            "method",
            "Experiment method",
            "textarea",
            a.thesis.method || "",
          ),
          field(
            "falsification",
            "Falsification condition",
            "textarea",
            a.thesis.falsification || "",
          ),
          field(
            "risks",
            "Correctness and resource risks",
            "textarea",
            a.thesis.risks || "",
          ),
        ],
        (d) => attemptCmd("thesis", d),
        "Publish thesis",
      );
      return;
    case "experiment":
      modal(
        "Record experiment",
        "Upload raw evidence first. A refuted or inconclusive experiment completes the investigation without a patch.",
        [
          field("outcome", "Outcome", "select", "supported", "", [
            "supported",
            "refuted",
            "inconclusive",
          ]),
          field("summary", "Correctness argument and paired benchmarks (Markdown)", "textarea", "", "Explain semantic equivalence and its limits. Include a table of workloads, units, baseline, candidate, paired change, pairs and uncertainty."),
          field("evidence", "Evidence artifact SHA-256"),
          field("environment", "Hardware, toolchain, and measurement setup"),
          field("workloads", "Workloads and fixture revisions"),
          field("baseline", "Exact baseline SHA", "text", t.baseline),
        ],
        (d) => attemptCmd("experiment", d),
        "Record experiment",
      );
      {
        const summary = $('#fields textarea[name="summary"]');
        const template = $("#report-template").content.textContent.trim();
        summary.closest("label").insertAdjacentHTML("afterend",
          '<button type="button" id="insert-report">Insert report template</button><details id="report-preview"><summary>Preview Markdown</summary><div></div></details>');
        const refresh = () => { $("#report-preview div").innerHTML = markdown(summary.value); };
        $("#insert-report").onclick = () => {
          summary.setRangeText(template, summary.selectionStart, summary.selectionEnd, "end");
          summary.focus();
          refresh();
        };
        summary.oninput = () => { if ($("#report-preview").open) refresh(); };
        $("#report-preview").ontoggle = refresh;
      }
      return;
    case "candidate":
      modal(
        "Submit patch",
        "Upload the diff first. The review target binds the exact commit, diff, thesis, evidence and pinned policy. Local claims still need independent verification.",
        [
          field("commit", "Candidate commit SHA"),
          field("diff", "Diff artifact SHA-256"),
          field("summary", "What changed and why", "textarea"),
        ],
        (d) => attemptCmd("candidate", d),
        "Submit candidate",
      );
      return;
    case "verification":
    case "machine":
    case "human": {
      const c = state.candidates.find((c) => c.id === a.candidate_id),
        policy = policyFor(t).policy,
        kind = name === "verification" ? "verification" : name;
      let fields = [];
      if (kind === "verification")
        fields.push(
          field(
            "check",
            "Required check",
            "select",
            policy.required_checks[0],
            "",
            policy.required_checks,
          ),
        );
      fields.push(
        field(
          "verdict",
          "Verdict",
          "select",
          kind === "human" ? "accept" : "pass",
          "",
          kind === "verification"
            ? ["pass", "fail", "incomplete", "inconclusive", "infra"]
            : kind === "machine"
              ? ["pass", "changes", "judgment"]
              : ["accept", "changes", "evidence", "reject"],
        ),
        field("summary", "Reasoning and limits", "textarea"),
      );
      if (kind !== "human")
        fields.push(
          field("evidence", "Review / verification artifact SHA-256"),
        );
      if (kind === "machine")
        fields.push(
          field(
            "findings",
            "Source-backed findings (JSON array)",
            "json",
            "[]",
            "Each finding has rule, severity (blocking/advisory), reason, and evidence. Use a rule ID from the pinned policy.",
          ),
        );
      modal(
        kind === "human"
          ? "Human review"
          : kind === "machine"
            ? "Machine review"
            : "Independent verification",
        "This report applies only to review target " +
          c.target.slice(0, 16) +
          ". Include evidence actually produced by the independent check.",
        fields,
        (d) => {
          if (d.findings) d.findings = JSON.parse(d.findings);
          return attemptCmd("review", { ...d, kind, target: c.target });
        },
        "Submit review",
      );
      return;
    }
    case "upstream":
      modal(
        "Record upstream outcome",
        "Track an existing submission. This does not open or modify a pull request.",
        [
          field("url", "Upstream pull request URL", "url"),
          field("status", "Status", "select", "open", "", [
            "open",
            "merged",
            "rejected",
          ]),
          field("note", "Lineage and outcome notes", "textarea"),
        ],
        (d) => attemptCmd("upstream", d),
        "Record outcome",
      );
      return;
    case "upload":
      modal(
        "Upload evidence",
        "Small artifacts stay in the SQLite database. Preserve raw runs and environment details; reviewers need more than an aggregate speedup.",
        [field("file", "Artifact", "file")],
        async (_, form) => {
          const file = form.get("file");
          if (file.size > 4 * 1024 * 1024)
            throw new Error("Artifact exceeds 4 MiB");
          const r = await api("/api/v1/artifacts", {
            method: "POST",
            headers: {
              "Content-Type": file.type || "application/octet-stream",
            },
            body: file,
          });
          await load();
          setTimeout(
            () =>
              modal(
                "Evidence stored",
                "Copy this hash into your experiment, candidate or review.",
                [field("hash", "SHA-256 artifact hash", "text", r.hash)],
                async () => {},
                "Done",
              ),
            0,
          );
        },
        "Upload",
      );
      return;
    case "policy":
      modal(
        "Edit campaign policy",
        "Edit scope, workloads, check names, conventions and lease limits. Research criteria apply to new tasks. Assignment limits apply to new leases and renewals.",
        [
          field(
            "policy",
            "Policy JSON",
            "json",
            JSON.stringify(currentPolicy().policy, null, 2),
          ),
        ],
        (d) => command("policy", "", currentPolicy().id, JSON.parse(d.policy)),
        "Publish revision",
      );
      return;
  }
}
$("#action-form").addEventListener("submit", async (e) => {
  e.preventDefault();
  const button = $("#submit-dialog");
  button.disabled = true;
  $("#form-error").textContent = "";
  try {
    const form = new FormData(e.target);
    await submitAction(Object.fromEntries(form), form);
    $("#dialog").close();
  } catch (err) {
    $("#form-error").textContent = err.message;
    if (err.status === 409 || err.status === 410) await load();
  } finally {
    button.disabled = false;
  }
});
$("#close-dialog").onclick = $("#cancel-dialog").onclick = () =>
  $("#dialog").close();
document.addEventListener("click", async (e) => {
  const b = e.target.closest("[data-action]");
  if (!b) return;
  b.disabled = true;
  try {
    await action(b.dataset.action, b.dataset.id);
  } catch (err) {
    toast(err.message);
    if (err.status === 409 || err.status === 410) await load();
  } finally {
    b.disabled = false;
  }
});
async function login(data) {
  try {
    await api("/login", {
      method: "POST",
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify(data),
    });
    $("#login-error").textContent = "";
    $("#login-form").reset();
    history.replaceState(null, "", location.hash === "#agents" ? "/#agents" : "/#board");
    location.reload();
  } catch (e) {
    $("#login-error").textContent = e.message;
  }
}
$("#login-form").onsubmit = (e) => {
  e.preventDefault();
  login(Object.fromEntries(new FormData(e.target)));
};
document
  .querySelectorAll("[data-login]")
  .forEach((b) => (b.onclick = () => login({ role: b.dataset.login })));
if (member) $("#logout").onclick = async () => {
  await api("/logout", { method: "POST" });
  location.replace("/");
};
window.addEventListener("hashchange", () => {
  if (!isOverview() && !["#login", "#agents"].includes(location.hash) && state && !$("#app").classList.contains("hidden")) {
    render();
  } else {
    load();
    if (isOverview()) refreshOverview();
  }
});
window.addEventListener("focus", () => {
  if (isOverview()) refreshOverview();
  else if (!document.querySelector("dialog[open]")) load();
});
formatUpdateTimes();
window.setInterval(refreshOverview, 30000);
load();
