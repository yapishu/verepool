PRAGMA foreign_keys = ON;
CREATE TABLE IF NOT EXISTS users (
 id TEXT PRIMARY KEY, name TEXT NOT NULL UNIQUE, role TEXT NOT NULL CHECK(role IN ('admin','contributor','reviewer','verifier','machine'))
);
CREATE TABLE IF NOT EXISTS credentials (
 hash TEXT PRIMARY KEY, user_id TEXT NOT NULL REFERENCES users(id), revoked INTEGER NOT NULL DEFAULT 0
);
CREATE TABLE IF NOT EXISTS policies (
 id INTEGER PRIMARY KEY, body TEXT NOT NULL CHECK(json_valid(body)), actor TEXT NOT NULL REFERENCES users(id), created TEXT NOT NULL
);
CREATE TABLE IF NOT EXISTS proposals (
 id TEXT PRIMARY KEY, title TEXT NOT NULL, body TEXT NOT NULL, owner TEXT NOT NULL REFERENCES users(id), state TEXT NOT NULL, revision INTEGER NOT NULL, created TEXT NOT NULL
);
CREATE TABLE IF NOT EXISTS tasks (
 id TEXT PRIMARY KEY, proposal_id TEXT NOT NULL REFERENCES proposals(id), title TEXT NOT NULL, body TEXT NOT NULL,
 baseline TEXT NOT NULL, policy_id INTEGER NOT NULL REFERENCES policies(id), priority INTEGER NOT NULL,
 state TEXT NOT NULL, revision INTEGER NOT NULL, created TEXT NOT NULL
);
CREATE TABLE IF NOT EXISTS attempts (
 id TEXT PRIMARY KEY, task_id TEXT NOT NULL REFERENCES tasks(id), owner TEXT NOT NULL REFERENCES users(id),
 stage TEXT NOT NULL, outcome TEXT NOT NULL DEFAULT '', revision INTEGER NOT NULL,
 lease_token TEXT NOT NULL DEFAULT '', lease_until INTEGER NOT NULL DEFAULT 0, lease_max INTEGER NOT NULL DEFAULT 0,
 thesis TEXT NOT NULL DEFAULT '{}', experiment TEXT NOT NULL DEFAULT '{}', candidate_id TEXT NOT NULL DEFAULT '', created TEXT NOT NULL
);
CREATE UNIQUE INDEX IF NOT EXISTS one_active_attempt ON attempts(task_id) WHERE stage NOT IN ('done','interrupted');
CREATE TABLE IF NOT EXISTS artifacts (
 hash TEXT PRIMARY KEY, body BLOB NOT NULL, size INTEGER NOT NULL, media_type TEXT NOT NULL, created TEXT NOT NULL
);
CREATE TABLE IF NOT EXISTS artifact_owners (
 hash TEXT NOT NULL REFERENCES artifacts(hash), owner TEXT NOT NULL REFERENCES users(id), PRIMARY KEY(hash,owner)
);
CREATE TABLE IF NOT EXISTS candidates (
 id TEXT PRIMARY KEY, attempt_id TEXT NOT NULL REFERENCES attempts(id), commit_sha TEXT NOT NULL,
 diff_hash TEXT NOT NULL REFERENCES artifacts(hash), target TEXT NOT NULL UNIQUE, manifest TEXT NOT NULL CHECK(json_valid(manifest)), created TEXT NOT NULL
);
CREATE TABLE IF NOT EXISTS reviews (
 id TEXT PRIMARY KEY, candidate_id TEXT NOT NULL REFERENCES candidates(id), actor TEXT NOT NULL REFERENCES users(id),
 kind TEXT NOT NULL, check_name TEXT NOT NULL DEFAULT '', verdict TEXT NOT NULL, body TEXT NOT NULL CHECK(json_valid(body)), created TEXT NOT NULL
);
CREATE TABLE IF NOT EXISTS events (
 sequence INTEGER PRIMARY KEY AUTOINCREMENT, actor TEXT NOT NULL REFERENCES users(id), entity TEXT NOT NULL,
 action TEXT NOT NULL, body TEXT NOT NULL CHECK(json_valid(body)), created TEXT NOT NULL
);
CREATE TABLE IF NOT EXISTS commands (
 actor TEXT NOT NULL REFERENCES users(id), key TEXT NOT NULL, request_hash TEXT NOT NULL, response TEXT NOT NULL, PRIMARY KEY(actor,key)
);
CREATE INDEX IF NOT EXISTS events_by_action_sequence ON events(action,sequence);
CREATE INDEX IF NOT EXISTS thesis_by_attempt ON events(entity,sequence) WHERE action='thesis';
CREATE TABLE IF NOT EXISTS proposal_sources (
 proposal_id TEXT PRIMARY KEY REFERENCES proposals(id), experiment_sequence INTEGER NOT NULL REFERENCES events(sequence)
);
CREATE TABLE IF NOT EXISTS proposal_assessments (
 proposal_id TEXT NOT NULL REFERENCES proposals(id), revision INTEGER NOT NULL,
 actor TEXT NOT NULL REFERENCES users(id), recommendation TEXT NOT NULL, reason TEXT NOT NULL,
 PRIMARY KEY(proposal_id,revision,actor)
);
CREATE TABLE IF NOT EXISTS token_usage (
 actor TEXT NOT NULL REFERENCES users(id), session TEXT NOT NULL,
 input_tokens INTEGER NOT NULL CHECK(input_tokens>=0), output_tokens INTEGER NOT NULL CHECK(output_tokens>=0),
 PRIMARY KEY(actor,session)
);
CREATE TABLE IF NOT EXISTS usage_samples (
 actor TEXT NOT NULL REFERENCES users(id), created TEXT NOT NULL, model TEXT NOT NULL,
 input_tokens INTEGER NOT NULL, output_tokens INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS usage_samples_by_time ON usage_samples(created);
CREATE INDEX IF NOT EXISTS events_by_time ON events(created);
CREATE TABLE IF NOT EXISTS usage_session_models (
 actor TEXT NOT NULL REFERENCES users(id), session TEXT NOT NULL, model TEXT NOT NULL,
 PRIMARY KEY(actor,session)
);
CREATE INDEX IF NOT EXISTS events_by_actor_sequence ON events(actor,sequence);
