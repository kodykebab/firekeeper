package store

// Times are milliseconds since 1970. Zero means "never".
var migrations = []string{`
CREATE TABLE meta (
	one INTEGER PRIMARY KEY CHECK (one = 1),
	authority_id TEXT NOT NULL,
	epoch INTEGER NOT NULL
) STRICT;

CREATE TABLE nodes (
	id TEXT PRIMARY KEY,
	name TEXT NOT NULL UNIQUE,
	public_key BLOB NOT NULL UNIQUE,
	approved INTEGER NOT NULL,
	created_at INTEGER NOT NULL,
	information TEXT NOT NULL DEFAULT '{}',
	-- the epoch in which the controller and the agent last agreed about history
	epoch INTEGER NOT NULL
) STRICT;

CREATE TABLE devices (
	id TEXT PRIMARY KEY,
	name TEXT NOT NULL,
	public_key BLOB NOT NULL UNIQUE,
	approved INTEGER NOT NULL,
	created_at INTEGER NOT NULL
) STRICT;

CREATE TABLE grants (
	device_id TEXT NOT NULL REFERENCES devices ON DELETE CASCADE,
	role TEXT NOT NULL,
	node_id TEXT NOT NULL DEFAULT '',
	stack TEXT NOT NULL DEFAULT '',
	PRIMARY KEY (device_id, role, node_id, stack)
) STRICT;

CREATE TABLE invites (
	secret_hash BLOB PRIMARY KEY,
	kind TEXT NOT NULL,
	name TEXT NOT NULL,
	role TEXT NOT NULL,
	needs_approval INTEGER NOT NULL,
	expires_at INTEGER NOT NULL,
	used_at INTEGER NOT NULL DEFAULT 0
) STRICT;

CREATE TABLE stacks (
	name TEXT PRIMARY KEY,
	node_id TEXT NOT NULL REFERENCES nodes,
	revision INTEGER NOT NULL
) STRICT;

CREATE TABLE volumes (
	stack TEXT NOT NULL REFERENCES stacks ON DELETE CASCADE,
	name TEXT NOT NULL,
	directory TEXT NOT NULL,
	filesystem_uuid TEXT NOT NULL,
	PRIMARY KEY (stack, name)
) STRICT;

CREATE TABLE workloads (
	id TEXT PRIMARY KEY,
	stack TEXT NOT NULL REFERENCES stacks,
	name TEXT NOT NULL,
	generation INTEGER NOT NULL,
	hash TEXT NOT NULL,
	content BLOB NOT NULL,
	UNIQUE (stack, name)
) STRICT;

CREATE TABLE observations (
	workload_id TEXT PRIMARY KEY REFERENCES workloads ON DELETE CASCADE,
	status TEXT NOT NULL,
	observed_at INTEGER NOT NULL
) STRICT;

CREATE TABLE jobs (
	sequence INTEGER PRIMARY KEY AUTOINCREMENT,
	id TEXT NOT NULL UNIQUE,
	workload_id TEXT NOT NULL,
	stack TEXT NOT NULL,
	workload TEXT NOT NULL,
	generation INTEGER NOT NULL,
	kind TEXT NOT NULL,
	state TEXT NOT NULL,
	reason TEXT NOT NULL DEFAULT '',
	detail TEXT NOT NULL DEFAULT '',
	actor TEXT NOT NULL,
	created_at INTEGER NOT NULL,
	finished_at INTEGER NOT NULL DEFAULT 0
) STRICT;
CREATE INDEX jobs_of_workload ON jobs (workload_id, finished_at);

CREATE TABLE requests (
	actor TEXT NOT NULL,
	id TEXT NOT NULL,
	hash BLOB NOT NULL,
	reply BLOB NOT NULL,
	created_at INTEGER NOT NULL,
	PRIMARY KEY (actor, id)
) STRICT;

CREATE TABLE events (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	time INTEGER NOT NULL,
	severity TEXT NOT NULL,
	kind TEXT NOT NULL,
	message TEXT NOT NULL,
	actor TEXT NOT NULL,
	node TEXT NOT NULL,
	stack TEXT NOT NULL,
	workload TEXT NOT NULL
) STRICT;

CREATE TABLE secrets (
	name TEXT PRIMARY KEY,
	version INTEGER NOT NULL,
	value BLOB NOT NULL,
	updated_at INTEGER NOT NULL
) STRICT;
`, `
CREATE TABLE observed (
	id TEXT PRIMARY KEY,
	node_id TEXT NOT NULL REFERENCES nodes ON DELETE CASCADE,
	description TEXT NOT NULL,
	seen_at INTEGER NOT NULL
) STRICT;
`, `
CREATE TABLE deploys (
	sequence INTEGER PRIMARY KEY AUTOINCREMENT,
	workload_id TEXT NOT NULL REFERENCES workloads ON DELETE CASCADE,
	image TEXT NOT NULL,
	actor TEXT NOT NULL,
	created_at INTEGER NOT NULL,
	UNIQUE (workload_id, image)
) STRICT;
`, `
CREATE TABLE passkeys (
	device_id TEXT PRIMARY KEY REFERENCES devices ON DELETE CASCADE,
	credential TEXT NOT NULL,
	-- the encrypted private key of the device. The controller uses it for the browser, which cannot hold it
	device_key BLOB NOT NULL
) STRICT;
`, `
ALTER TABLE nodes ADD COLUMN machine TEXT NOT NULL DEFAULT '{}';
ALTER TABLE nodes ADD COLUMN refused_machine TEXT NOT NULL DEFAULT '{}';
`, `
CREATE TABLE cloudflare (
	one INTEGER PRIMARY KEY CHECK (one = 1),
	account_id TEXT NOT NULL,
	tunnel_id TEXT NOT NULL,
	api_key BLOB NOT NULL,
	tunnel_token BLOB NOT NULL,
	leaving INTEGER NOT NULL
) STRICT;
`, `
ALTER TABLE nodes ADD COLUMN build_limits TEXT NOT NULL DEFAULT '{}';
`, `
-- null until an admin chooses
ALTER TABLE meta ADD COLUMN shells_allowed INTEGER;
`, `
-- null without backups
ALTER TABLE stacks ADD COLUMN backup TEXT;

CREATE TABLE backup_targets (
	name TEXT PRIMARY KEY,
	content BLOB NOT NULL
) STRICT;

-- outlives its stack, so a removed stack can come back
CREATE TABLE backup_repositories (
	stack TEXT NOT NULL,
	target TEXT NOT NULL REFERENCES backup_targets,
	path TEXT NOT NULL UNIQUE,
	password BLOB NOT NULL,
	status TEXT NOT NULL DEFAULT '{}',
	PRIMARY KEY (stack, target)
) STRICT;

CREATE TABLE backup_requests (
	id TEXT PRIMARY KEY,
	node_id TEXT NOT NULL REFERENCES nodes ON DELETE CASCADE,
	stack TEXT NOT NULL,
	target TEXT NOT NULL REFERENCES backup_targets,
	content TEXT NOT NULL,
	actor TEXT NOT NULL,
	created_at INTEGER NOT NULL,
	finished_at INTEGER NOT NULL DEFAULT 0,
	error TEXT NOT NULL DEFAULT ''
) STRICT;
`, `
CREATE TABLE channels (
	name TEXT PRIMARY KEY,
	content BLOB NOT NULL,
	sent_at INTEGER NOT NULL,
	problem TEXT NOT NULL DEFAULT ''
) STRICT;

CREATE TABLE problems (
	id TEXT PRIMARY KEY,
	content TEXT NOT NULL
) STRICT;

-- messages that wait for their channel
CREATE TABLE messages (
	sequence INTEGER PRIMARY KEY AUTOINCREMENT,
	channel TEXT NOT NULL REFERENCES channels ON DELETE CASCADE,
	content TEXT NOT NULL,
	created_at INTEGER NOT NULL
) STRICT;
`, `
ALTER TABLE nodes ADD COLUMN sleep TEXT NOT NULL DEFAULT '{}';
ALTER TABLE nodes ADD COLUMN wake_test TEXT NOT NULL DEFAULT '{}';
`, `
ALTER TABLE volumes ADD COLUMN managed INTEGER NOT NULL DEFAULT 0;
`, `
-- the last update of an app in each stack
CREATE TABLE updates (
	stack TEXT PRIMARY KEY REFERENCES stacks ON DELETE CASCADE,
	content TEXT NOT NULL
) STRICT;
`, `
-- the last move of each stack to another node
CREATE TABLE moves (
	stack TEXT PRIMARY KEY REFERENCES stacks ON DELETE CASCADE,
	content TEXT NOT NULL
) STRICT;
`, `
-- the catalogs that a user added.
CREATE TABLE catalogs (
	name TEXT PRIMARY KEY,
	url TEXT NOT NULL,
	content TEXT NOT NULL,
	tried_at INTEGER NOT NULL,
	problem TEXT NOT NULL DEFAULT ''
) STRICT;
`, `
-- the names that a stack gives to workloads of other stacks. A target can be absent.
CREATE TABLE links (
	stack TEXT NOT NULL REFERENCES stacks ON DELETE CASCADE,
	name TEXT NOT NULL,
	target_stack TEXT NOT NULL,
	target_workload TEXT NOT NULL,
	port INTEGER NOT NULL,
	PRIMARY KEY (stack, name)
) STRICT;
`, `
CREATE TABLE github (
	id INTEGER PRIMARY KEY CHECK (id = 1),
	token BLOB NOT NULL
) STRICT;

-- the newest commit that Firekeeper tried to deploy for each workload
CREATE TABLE commits (
	workload_id TEXT PRIMARY KEY REFERENCES workloads ON DELETE CASCADE,
	content TEXT NOT NULL,
	log BLOB NOT NULL DEFAULT ''
) STRICT;

ALTER TABLE stacks ADD COLUMN previews INTEGER NOT NULL DEFAULT 0;

-- the copies of stacks for pull requests. A row stays when the user removes the copy, so that it does not come back.
CREATE TABLE previews (
	stack TEXT PRIMARY KEY,
	parent TEXT NOT NULL,
	content TEXT NOT NULL
) STRICT;
`, `
ALTER TABLE stacks ADD COLUMN replace_on_unreachable INTEGER NOT NULL DEFAULT 0;

-- workloads that a lost node may still run after their stack got another node. The content is the removal.
CREATE TABLE old_copies (
	node_id TEXT NOT NULL REFERENCES nodes ON DELETE CASCADE,
	workload_id TEXT NOT NULL,
	generation INTEGER NOT NULL,
	hash TEXT NOT NULL,
	content BLOB NOT NULL,
	PRIMARY KEY (node_id, workload_id)
) STRICT;
`, `
ALTER TABLE volumes ADD COLUMN existing TEXT NOT NULL DEFAULT '';
`, `
-- the last time that containers of Firekeeper took the place of the existing ones in each stack
CREATE TABLE conversions (
	stack TEXT PRIMARY KEY REFERENCES stacks ON DELETE CASCADE,
	content TEXT NOT NULL
) STRICT;
`, `
-- saving_suggestions counts the average use of memory instead of the highest one
ALTER TABLE meta ADD COLUMN saving_suggestions INTEGER NOT NULL DEFAULT 0;
`, `
ALTER TABLE volumes ADD COLUMN preview INTEGER NOT NULL DEFAULT 0;
`, `
-- a deploy is now every build, also one without an image
ALTER TABLE deploys RENAME TO old_deploys;
CREATE TABLE deploys (
	sequence INTEGER PRIMARY KEY AUTOINCREMENT,
	id TEXT NOT NULL UNIQUE,
	workload_id TEXT NOT NULL REFERENCES workloads ON DELETE CASCADE,
	actor TEXT NOT NULL,
	created_at INTEGER NOT NULL,
	image TEXT NOT NULL,
	content TEXT NOT NULL,
	log BLOB NOT NULL DEFAULT x''
) STRICT;
INSERT INTO deploys (sequence, id, workload_id, actor, created_at, image, content)
	SELECT sequence, lower(hex(randomblob(16))), workload_id, actor, created_at, image, '{}' FROM old_deploys;
DROP TABLE old_deploys;
CREATE INDEX deploys_of_workload ON deploys (workload_id, sequence);
ALTER TABLE commits DROP COLUMN log;
`, `
ALTER TABLE github ADD COLUMN commit_statuses INTEGER NOT NULL DEFAULT 0;

-- the last status that GitHub got for each workload. It stays after the workload, because the status can still need an end
CREATE TABLE commit_statuses (
	workload_id TEXT PRIMARY KEY,
	content TEXT NOT NULL
) STRICT;
`, `
-- One result per app and open pull request. A test can never be a rollback target.
CREATE TABLE pull_tests (
	workload_id TEXT NOT NULL REFERENCES workloads ON DELETE CASCADE,
	number INTEGER NOT NULL,
	id TEXT NOT NULL UNIQUE,
	created_at INTEGER NOT NULL,
	content TEXT NOT NULL,
	log BLOB NOT NULL DEFAULT x'',
	PRIMARY KEY (workload_id, number)
) STRICT;
`, `
ALTER TABLE channels ADD COLUMN filter TEXT NOT NULL DEFAULT '{}';

-- A recovery follows the original failure, even after a filter change.
CREATE TABLE problem_channels (
	problem TEXT NOT NULL REFERENCES problems(id) ON DELETE CASCADE,
	channel TEXT NOT NULL REFERENCES channels(name) ON DELETE CASCADE,
	PRIMARY KEY (problem, channel)
) STRICT;
INSERT INTO problem_channels SELECT problems.id, channels.name FROM problems CROSS JOIN channels
 WHERE json_extract(problems.content, '$.reported') = 1 AND problems.id NOT LIKE 'disk/%';
`, `
ALTER TABLE meta ADD COLUMN strategy TEXT NOT NULL DEFAULT 'balanced';
ALTER TABLE nodes ADD COLUMN labels TEXT NOT NULL DEFAULT '{}';
ALTER TABLE stacks ADD COLUMN placement TEXT NOT NULL DEFAULT '{}';
`, `
ALTER TABLE meta ADD COLUMN margin_percent INTEGER NOT NULL DEFAULT 50;
`, `
CREATE TABLE image_checks (
 workload TEXT PRIMARY KEY REFERENCES workloads ON DELETE CASCADE,
 content TEXT NOT NULL
) STRICT;
`}
