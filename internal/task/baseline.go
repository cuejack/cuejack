package task

// baseline creates the ledger at version floor (step 120), the schema that
// ledger steps 1 to 120 made. It is generated from that schema and never
// edited: a later change is a new step after it. A new ledger gets it with
// its rows: the settings, this machine's identity and the time from which
// usage is captured. A comment stands before its statement, not in it, so
// it is no part of the ledger's own schema text.
const baseline = `
CREATE TABLE settings (
  id INTEGER PRIMARY KEY CHECK(id=1),
  revision INTEGER NOT NULL CHECK(revision>=0),
  body TEXT NOT NULL CHECK(json_valid(body))
);
-- cleanup_tries and harness_seen are NULL while unknown (types.go,
-- Session). config_seq is one more than the last on each merge of a
-- configuration, so model advice takes the last one written, not the last
-- config_at, which goes back with the clock.
CREATE TABLE sessions (
  sequence INTEGER PRIMARY KEY AUTOINCREMENT,
  id TEXT NOT NULL UNIQUE,
  context_id TEXT NOT NULL UNIQUE REFERENCES contexts(id),
  profile TEXT NOT NULL,
  cwd TEXT NOT NULL,
  incarnation TEXT,
  state TEXT NOT NULL CHECK(state IN ('open','closing','closed')),
  journal_cursor INTEGER NOT NULL DEFAULT 0 CHECK(journal_cursor>=0),
  capabilities TEXT CHECK(capabilities IS NULL OR json_valid(capabilities)),
  created_at TEXT NOT NULL,
  closed_at TEXT,
  config TEXT CHECK(config IS NULL OR json_valid(config)),
  unreachable TEXT CHECK(unreachable IS NULL OR length(unreachable) BETWEEN 1 AND 4096),
  unreachable_since TEXT,
  config_at TEXT,
  turn_settings TEXT CHECK(turn_settings IS NULL OR json_valid(turn_settings)),
  wakes TEXT,
  edge TEXT CHECK(edge IN ('running','idle')),
  cycle_since TEXT,
  cleanup TEXT NOT NULL DEFAULT '' CHECK(cleanup IN ('','pending','deleted','kept')),
  cleanup_detail TEXT NOT NULL DEFAULT '' CHECK(length(cleanup_detail)<=1024),
  cleanup_tries INTEGER DEFAULT 0 CHECK(cleanup_tries IS NULL OR cleanup_tries>=0),
  harness_seen TEXT DEFAULT '' CHECK(harness_seen IS NULL OR harness_seen IN ('','created','none')),
  retired_at TEXT,
  config_seq INTEGER,
  CHECK((state='closed') = (closed_at IS NOT NULL)),
  CHECK(retired_at IS NULL OR state='closed'),
  CHECK(cleanup='' OR state<>'open')
);
CREATE INDEX sessions_config_order ON sessions(config_seq);
CREATE TABLE task_references (
  task_id TEXT NOT NULL REFERENCES tasks(id),
  position INTEGER NOT NULL CHECK(position>=0),
  reference_id TEXT NOT NULL REFERENCES tasks(id),
  PRIMARY KEY(task_id, position)
);
CREATE TABLE approvals (
  sequence INTEGER PRIMARY KEY AUTOINCREMENT,
  id TEXT NOT NULL UNIQUE,
  session_id TEXT NOT NULL REFERENCES sessions(id),
  host_id TEXT NOT NULL,
  task_id TEXT NOT NULL REFERENCES tasks(id),
  attempt_id TEXT NOT NULL REFERENCES attempts(id),
  tool_call TEXT NOT NULL CHECK(json_valid(tool_call)),
  options TEXT NOT NULL CHECK(json_valid(options)),
  request TEXT NOT NULL CHECK(json_valid(request)),
  state TEXT NOT NULL CHECK(state IN ('pending','resolved','withdrawn','lost')),
  escalated INTEGER NOT NULL DEFAULT 0 CHECK(escalated IN (0,1)),
  escalation_reason TEXT,
  decision TEXT,
  decided_by TEXT CHECK(decided_by IN ('agent','owner')),
  reason TEXT,
  relayed INTEGER NOT NULL DEFAULT 0 CHECK(relayed IN (0,1)),
  outcome TEXT,
  outcome_by TEXT,
  created_at TEXT NOT NULL,
  decided_at TEXT,
  device_id TEXT REFERENCES devices(id),
  UNIQUE(session_id, host_id),
  CHECK((decision IS NULL) = (decided_by IS NULL))
);
-- For the delegation read (tasks_created).
CREATE INDEX approvals_task ON approvals(task_id);
CREATE TABLE activity (
  sequence INTEGER PRIMARY KEY AUTOINCREMENT,
  task_id TEXT NOT NULL REFERENCES tasks(id),
  attempt_id TEXT NOT NULL REFERENCES attempts(id),
  line TEXT NOT NULL,
  at TEXT NOT NULL DEFAULT '',
  entry TEXT CHECK(entry IS NULL OR (json_valid(entry) AND length(CAST(entry AS BLOB))<=65536)),
  approval_id TEXT REFERENCES approvals(id)
);
CREATE INDEX activity_attempt ON activity(attempt_id, sequence);
CREATE TABLE events (
  sequence INTEGER PRIMARY KEY AUTOINCREMENT,
  task_id TEXT NOT NULL REFERENCES tasks(id),
  attempt_id TEXT REFERENCES attempts(id),
  generation INTEGER NOT NULL CHECK(generation>=0),
  kind TEXT NOT NULL,
  detail TEXT NOT NULL DEFAULT '',
  created_at TEXT NOT NULL,
  device_id TEXT REFERENCES devices(id)
);
CREATE INDEX events_task ON events(task_id, sequence);
CREATE TABLE originators (
  id TEXT PRIMARY KEY CHECK(length(id) BETWEEN 1 AND 256),
  address TEXT NOT NULL CHECK(json_valid(address)),
  status TEXT NOT NULL DEFAULT '',
  created_at TEXT NOT NULL,
  updated_at TEXT NOT NULL,
  waiter TEXT CHECK(waiter IS NULL OR length(waiter) BETWEEN 1 AND 128),
  seen_at TEXT,
  released_at TEXT,
  incarnation INTEGER NOT NULL DEFAULT 0 CHECK(incarnation>=0),
  hook_at TEXT
);
-- handed_at is when a pull read was first given the digest's text (NULL:
-- never), whatever push send the row also carries. removed is how many of
-- its notices the ledger deleted with their table later. first_sequence:
-- handoffOrder.
CREATE TABLE digests (
  sequence INTEGER PRIMARY KEY AUTOINCREMENT,
  id TEXT NOT NULL UNIQUE,
  originator TEXT NOT NULL CHECK(length(originator) BETWEEN 1 AND 256),
  phase TEXT NOT NULL CHECK(phase IN ('sending','delivered','closed','handed')),
  detail TEXT NOT NULL DEFAULT '',
  created_at TEXT NOT NULL,
  updated_at TEXT NOT NULL,
  sent INTEGER NOT NULL DEFAULT 0 CHECK(sent IN (0,1)),
  handed_at TEXT,
  removed INTEGER NOT NULL DEFAULT 0 CHECK(removed>=0),
  first_sequence INTEGER,
  CHECK(phase<>'handed' OR handed_at IS NOT NULL)
);
CREATE INDEX digests_open ON digests(originator, sequence) WHERE phase='sending';
-- A role's digests with handoff evidence, newest first (handoffEvidence,
-- handoffOrder).
CREATE INDEX digests_handoff ON digests(originator, COALESCE(first_sequence,sequence)) WHERE (handed_at IS NOT NULL OR phase='delivered' OR sent=1);
CREATE TABLE digest_notices (
  digest_id TEXT NOT NULL REFERENCES digests(id),
  notice_id TEXT NOT NULL REFERENCES notices(id),
  route_version INTEGER NOT NULL CHECK(route_version>=1),
  position INTEGER NOT NULL DEFAULT 0,
  PRIMARY KEY(digest_id, notice_id)
);
CREATE INDEX digest_notices_notice ON digest_notices(notice_id);
CREATE TABLE offers (
  originator TEXT NOT NULL CHECK(length(originator) BETWEEN 1 AND 256),
  task_id TEXT NOT NULL REFERENCES tasks(id),
  created_at TEXT NOT NULL,
  PRIMARY KEY(originator, task_id)
);
-- task_titled: the task name is a title Cuejack may push. made_in is the
-- harness's own record of the client that made a session, raw, '' until
-- read. turned: the session has run a turn; only one registered untried
-- starts at 0.
CREATE TABLE agents (
  handle TEXT PRIMARY KEY CHECK(length(handle) BETWEEN 3 AND 128),
  kind TEXT NOT NULL CHECK(kind IN ('session','executor','joined')),
  harness TEXT NOT NULL CHECK(length(harness)<=64),
  surface TEXT NOT NULL CHECK(length(surface)<=64),
  native_key TEXT NOT NULL CHECK(length(native_key) BETWEEN 1 AND 256),
  originator TEXT CHECK(originator IS NULL OR length(originator) BETWEEN 1 AND 256),
  repository TEXT NOT NULL DEFAULT '',
  cwd TEXT NOT NULL DEFAULT '',
  name TEXT NOT NULL DEFAULT '' CHECK(length(name)<=128),
  state TEXT NOT NULL CHECK(state IN ('active','left','gone')),
  address TEXT NOT NULL DEFAULT '{}' CHECK(json_valid(address)),
  observation TEXT CHECK(observation IS NULL OR (json_valid(observation) AND length(CAST(observation AS BLOB))<=16384)),
  generation TEXT NOT NULL DEFAULT '',
  report_seq INTEGER NOT NULL DEFAULT 0 CHECK(report_seq>=0),
  observed_at TEXT,
  created_at TEXT NOT NULL,
  updated_at TEXT NOT NULL,
  name_source TEXT NOT NULL DEFAULT '' CHECK(name_source IN ('','user','auto','preview')),
  grant_id TEXT NOT NULL DEFAULT '',
  owner_name TEXT NOT NULL DEFAULT '' CHECK(length(owner_name)<=128),
  task_name TEXT NOT NULL DEFAULT '' CHECK(length(task_name)<=128),
  auto_name TEXT NOT NULL DEFAULT '' CHECK(length(auto_name)<=128),
  forgotten INTEGER NOT NULL DEFAULT 0 CHECK(forgotten IN (0,1)),
  forget_reason TEXT NOT NULL DEFAULT '' CHECK(length(forget_reason)<=4096),
  forgot_at TEXT NOT NULL DEFAULT '',
  launcher TEXT NOT NULL DEFAULT '' CHECK(length(launcher)<=32),
  sighting TEXT NOT NULL DEFAULT '' CHECK(length(sighting)<=1024),
  contact_at TEXT NOT NULL DEFAULT '',
  task_titled INTEGER NOT NULL DEFAULT 0 CHECK(task_titled IN (0,1)),
  made_in TEXT NOT NULL DEFAULT '' CHECK(length(made_in)<=128),
  turned INTEGER NOT NULL DEFAULT 1 CHECK(turned IN (0,1)),
  UNIQUE(harness, surface, native_key),
  CHECK((kind='executor') = (originator IS NULL))
);
CREATE INDEX agents_originator ON agents(originator) WHERE originator IS NOT NULL;
CREATE INDEX agents_repository ON agents(repository);
CREATE INDEX agents_grant ON agents(grant_id) WHERE grant_id<>'';
-- A session entry by its native key.
CREATE INDEX agents_session_native ON agents(native_key) WHERE kind='session';
-- An executor's entry by its context id: every task read and every notice
-- read finds the task's executor handle there. Without it each scanned the
-- roster, which keeps every executor that ever ran.
CREATE INDEX agents_executor_native ON agents(native_key) WHERE kind='executor';
CREATE TABLE threads (
  sequence INTEGER PRIMARY KEY AUTOINCREMENT,
  id TEXT NOT NULL UNIQUE,
  hops INTEGER NOT NULL DEFAULT 0 CHECK(hops>=0),
  created_at TEXT NOT NULL,
  updated_at TEXT NOT NULL,
  pair TEXT CHECK(pair IS NULL OR length(pair) BETWEEN 3 AND 300)
);
CREATE UNIQUE INDEX threads_pair ON threads(pair) WHERE pair IS NOT NULL;
-- files is the identity of the send's files (filesSig), which its keyless
-- window compares.
CREATE TABLE sibling_sends (
  send_id TEXT PRIMARY KEY CHECK(length(send_id) BETWEEN 1 AND 256),
  session_id TEXT NOT NULL REFERENCES sessions(id),
  target TEXT NOT NULL,
  body TEXT NOT NULL,
  sent_at TEXT,
  created_at TEXT NOT NULL,
  ask INTEGER NOT NULL DEFAULT 0 CHECK(ask IN (0,1)),
  files TEXT NOT NULL DEFAULT ''
);
CREATE INDEX sibling_sends_request ON sibling_sends(session_id, target, sent_at);
-- from_cuejack: Cuejack itself wrote the message (siblingSend).
CREATE TABLE messages (
  sequence INTEGER PRIMARY KEY AUTOINCREMENT,
  id TEXT NOT NULL UNIQUE,
  task_id TEXT NOT NULL REFERENCES tasks(id),
  originator TEXT NOT NULL,
  request_key TEXT NOT NULL CHECK(length(request_key) BETWEEN 1 AND 256),
  text TEXT NOT NULL CHECK(length(text) BETWEEN 1 AND 262144),
  when_busy TEXT NOT NULL CHECK(when_busy IN ('followUp','steer','reject','interrupt')),
  state TEXT NOT NULL CHECK(state IN ('queued','sent','dropped')),
  attempt_id TEXT REFERENCES attempts(id),
  sender TEXT CHECK(sender IS NULL OR length(sender) BETWEEN 1 AND 128),
  thread_id TEXT REFERENCES threads(id),
  hop INTEGER NOT NULL DEFAULT 0 CHECK(hop>=0),
  created_at TEXT NOT NULL,
  delivery TEXT CHECK(delivery IS NULL OR delivery IN ('queue','steer','interrupt')),
  delivery_note TEXT CHECK(delivery_note IS NULL OR length(delivery_note)<=1024),
  steer_attempt TEXT REFERENCES attempts(id),
  steer TEXT CHECK(steer IS NULL OR steer IN ('pending','steered','new_turn','queued','unknown')),
  from_cuejack INTEGER NOT NULL DEFAULT 0 CHECK(from_cuejack IN (0,1)),
  UNIQUE(originator, request_key),
  CHECK((state='sent') = (attempt_id IS NOT NULL))
);
CREATE INDEX messages_queued ON messages(task_id, sequence) WHERE state='queued';
CREATE INDEX messages_steering ON messages(steer_attempt) WHERE steer='pending';
-- Window search of keyless repeats (tasks_recent).
CREATE INDEX messages_recent ON messages(originator, task_id, created_at);
CREATE TABLE session_turns (
  originator TEXT NOT NULL CHECK(length(originator) BETWEEN 1 AND 256),
  turn_id TEXT NOT NULL CHECK(length(turn_id) BETWEEN 1 AND 256),
  ended INTEGER NOT NULL DEFAULT 0 CHECK(ended IN (0,1)),
  seen_at TEXT NOT NULL,
  PRIMARY KEY(originator, turn_id)
);
-- The last two CHECKs tie columns that their writers set together: closed
-- with its time, and the time the activity was cut with the rule that cut
-- it.
CREATE TABLE contexts (
  sequence INTEGER PRIMARY KEY AUTOINCREMENT,
  id TEXT NOT NULL UNIQUE,
  originator TEXT NOT NULL CHECK(length(originator) BETWEEN 1 AND 256),
  profile TEXT NOT NULL CHECK(length(profile)<=64),
  cwd TEXT NOT NULL CHECK(cwd='' OR substr(cwd,1,1)='/'),
  adjust TEXT NOT NULL DEFAULT '{}' CHECK(json_valid(adjust)),
  closed INTEGER NOT NULL DEFAULT 0 CHECK(closed IN (0,1)),
  created_at TEXT NOT NULL,
  adjust_revision INTEGER NOT NULL DEFAULT 0 CHECK(adjust_revision>=0),
  adjust_answered INTEGER NOT NULL DEFAULT 0 CHECK(adjust_answered>=0),
  adjust_applied INTEGER NOT NULL DEFAULT 0 CHECK(adjust_applied>=0),
  adjust_good TEXT NOT NULL DEFAULT '{}' CHECK(json_valid(adjust_good)),
  adjust_pending TEXT NOT NULL DEFAULT '{}' CHECK(json_valid(adjust_pending)),
  adjust_effective TEXT NOT NULL DEFAULT '{}' CHECK(json_valid(adjust_effective)),
  adjust_error TEXT NOT NULL DEFAULT '',
  adjust_unverified TEXT NOT NULL DEFAULT '[]' CHECK(json_valid(adjust_unverified)),
  route TEXT CHECK(route IS NULL OR length(route) BETWEEN 1 AND 256),
  adjust_side_effects TEXT NOT NULL DEFAULT '{}' CHECK(json_valid(adjust_side_effects)),
  provider TEXT NOT NULL DEFAULT '' CHECK(length(provider)<=64),
  options TEXT NOT NULL DEFAULT '{}' CHECK(json_valid(options)),
  config TEXT CHECK(config IS NULL OR json_valid(config)),
  launch TEXT CHECK(launch IS NULL OR json_valid(launch)),
  kind TEXT NOT NULL DEFAULT 'executor' CHECK(kind IN ('executor','peer','swarm')),
  assignee TEXT CHECK(assignee IS NULL OR length(assignee) BETWEEN 1 AND 128),
  workspace_id TEXT REFERENCES workspaces(id),
  remote_from TEXT CHECK(remote_from IS NULL OR length(remote_from) BETWEEN 3 AND 256),
  remote_from_name TEXT CHECK(remote_from_name IS NULL OR length(remote_from_name) <= 512),
  keep_session INTEGER CHECK(keep_session IS NULL OR keep_session IN (0,1)),
  origin_grant TEXT NOT NULL DEFAULT '',
  origin_risky TEXT NOT NULL DEFAULT '' CHECK(origin_risky IN ('','ask','agents','never')),
  origin_all_macs INTEGER NOT NULL DEFAULT 1 CHECK(origin_all_macs IN (0,1)),
  origin_context TEXT NOT NULL DEFAULT '',
  origin_revision INTEGER NOT NULL DEFAULT 0 CHECK(origin_revision>=0),
  closed_at TEXT,
  activity_deleted_at TEXT,
  activity_deleted_by TEXT CHECK(activity_deleted_by IS NULL OR activity_deleted_by IN ('period','budget')),
  CHECK((kind='peer') = (assignee IS NOT NULL)),
  CHECK(kind<>'executor' OR ((profile<>'' OR provider<>'') AND cwd<>'')),
  CHECK(kind<>'swarm' OR (profile='' AND provider='' AND config IS NULL AND cwd<>'')),
  CHECK((closed=0) = (closed_at IS NULL)),
  CHECK((activity_deleted_at IS NULL) = (activity_deleted_by IS NULL))
);
CREATE INDEX contexts_assignee ON contexts(assignee) WHERE assignee IS NOT NULL;
CREATE INDEX contexts_workspace ON contexts(workspace_id) WHERE workspace_id IS NOT NULL;
-- tools_failed counts the failed tool calls of an idle turn; no tool
-- output is kept, since it is free text and may hold a secret. refused: the
-- provider refused the idle turn (a content filter); its message is
-- harness_error. files lists the uses a turn's text shows, in order, for
-- the driver's native delivery.
CREATE TABLE attempts (
  sequence INTEGER PRIMARY KEY AUTOINCREMENT,
  id TEXT NOT NULL UNIQUE,
  task_id TEXT NOT NULL REFERENCES tasks(id),
  generation INTEGER NOT NULL CHECK(generation>=0),
  session_id TEXT REFERENCES sessions(id),
  nonce TEXT NOT NULL UNIQUE,
  text TEXT NOT NULL,
  message_id TEXT UNIQUE REFERENCES messages(id),
  phase TEXT NOT NULL CHECK(phase IN ('pending','running','cancelling','draining','ended','cancelled','interrupted','uncertain','resolved','unsent')),
  host_turn INTEGER,
  stop_reason TEXT NOT NULL DEFAULT '',
  error TEXT NOT NULL DEFAULT '',
  idle INTEGER NOT NULL DEFAULT 0 CHECK(idle IN (0,1)),
  resolution TEXT,
  resolution_error TEXT,
  resolution_asserted INTEGER NOT NULL DEFAULT 0 CHECK(resolution_asserted IN (0,1)),
  resolution_basis TEXT CHECK(resolution_basis IN ('verified','owner-asserted')),
  created_at TEXT NOT NULL,
  ended_at TEXT,
  interrupt_requested INTEGER NOT NULL DEFAULT 0 CHECK(interrupt_requested IN (0,1)),
  delivery TEXT CHECK(delivery IN ('unsent','refused','delivered','unknown')),
  turn_id TEXT CHECK(turn_id IS NULL OR length(turn_id) BETWEEN 1 AND 256),
  background INTEGER NOT NULL DEFAULT 0 CHECK(background>=0),
  after_idle INTEGER NOT NULL DEFAULT 0 CHECK(after_idle>=0),
  after_idle_at TEXT,
  harness_error TEXT NOT NULL DEFAULT '' CHECK(length(harness_error)<=512),
  background_unknown INTEGER NOT NULL DEFAULT 0 CHECK(background_unknown IN (0,1)),
  settings TEXT CHECK(settings IS NULL OR json_valid(settings)),
  tools_failed INTEGER NOT NULL DEFAULT 0 CHECK(tools_failed>=0),
  refused INTEGER NOT NULL DEFAULT 0 CHECK(refused IN (0,1)),
  files TEXT NOT NULL DEFAULT '[]' CHECK(json_valid(files)),
  UNIQUE(session_id, host_turn),
  CHECK((session_id IS NULL) = (delivery IS NOT NULL))
);
CREATE INDEX attempts_task ON attempts(task_id, sequence);
CREATE INDEX attempts_turn ON attempts(turn_id) WHERE turn_id IS NOT NULL;
-- The recovered turns of a usage read's range. It repeats that query's own
-- predicates, so the planner can use it only for that query.
CREATE INDEX attempts_usage_recovered ON attempts(COALESCE(ended_at,created_at)) WHERE session_id IS NOT NULL AND host_turn IS NOT NULL AND phase IN ('ended','cancelled','interrupted','uncertain','resolved');
-- The hosted attempts by their end, '9999' for one without, so a range
-- seeks those that end in it or later, and the open ones. It holds every
-- column its read takes (tasks_created).
CREATE INDEX attempts_span ON attempts(COALESCE(ended_at,'9999'),created_at,ended_at,phase,session_id) WHERE session_id IS NOT NULL;
CREATE TABLE results (
  attempt_id TEXT PRIMARY KEY REFERENCES attempts(id),
  task_id TEXT NOT NULL REFERENCES tasks(id),
  source TEXT NOT NULL CHECK(source IN ('executor','daemon','peer')),
  outcome TEXT NOT NULL CHECK(outcome IN ('succeeded','failed')),
  summary TEXT NOT NULL,
  branch TEXT NOT NULL DEFAULT '',
  commits TEXT NOT NULL DEFAULT '[]' CHECK(json_valid(commits)),
  checks TEXT NOT NULL DEFAULT '[]' CHECK(json_valid(checks)),
  questions TEXT NOT NULL DEFAULT '[]' CHECK(json_valid(questions)),
  late INTEGER NOT NULL DEFAULT 0 CHECK(late IN (0,1)),
  created_at TEXT NOT NULL,
  accepted_at TEXT,
  outputs TEXT NOT NULL DEFAULT '{}' CHECK(json_valid(outputs) AND json_type(outputs)='object')
);
CREATE INDEX results_task ON results(task_id);
-- DoneSince reads only the reports accepted since its time, never every
-- task of the ledger.
CREATE INDEX results_accepted ON results(accepted_at) WHERE accepted_at IS NOT NULL;
CREATE TABLE provider_catalogs (
  provider TEXT PRIMARY KEY CHECK(length(provider) BETWEEN 1 AND 64),
  fingerprint TEXT NOT NULL DEFAULT '',
  catalog TEXT CHECK(catalog IS NULL OR json_valid(catalog)),
  probed_at TEXT,
  error TEXT NOT NULL DEFAULT '' CHECK(length(error)<=4096),
  failed_at TEXT
);
CREATE TABLE grants (
  id TEXT PRIMARY KEY CHECK(length(id) BETWEEN 8 AND 64),
  name TEXT NOT NULL CHECK(length(name) BETWEEN 1 AND 128),
  token_hash TEXT NOT NULL UNIQUE CHECK(length(token_hash)=64),
  created_at TEXT NOT NULL,
  revoked_at TEXT,
  used_at TEXT,
  kind TEXT NOT NULL DEFAULT 'app' CHECK(kind IN ('app','machine')),
  machine_id TEXT NOT NULL DEFAULT '',
  pairing_id TEXT NOT NULL DEFAULT '',
  scopes TEXT NOT NULL DEFAULT '{}',
  all_macs INTEGER NOT NULL DEFAULT 1 CHECK(all_macs IN (0,1)),
  risky TEXT NOT NULL DEFAULT 'agents' CHECK(risky IN ('ask','agents','never')),
  scope_revision INTEGER NOT NULL DEFAULT 0 CHECK(scope_revision>=0),
  client_id TEXT NOT NULL DEFAULT '' CHECK(length(client_id)<=2048),
  resource TEXT NOT NULL DEFAULT '' CHECK(length(resource)<=1024),
  refresh_hash TEXT CHECK(refresh_hash IS NULL OR length(refresh_hash)=64),
  refresh_expires TEXT NOT NULL DEFAULT ''
);
CREATE UNIQUE INDEX grants_refresh ON grants(refresh_hash) WHERE refresh_hash IS NOT NULL;
-- home is the directory the limit was seen on (NULL: unknown).
CREATE TABLE provider_limits (
  provider TEXT NOT NULL CHECK(length(provider) BETWEEN 1 AND 64),
  account TEXT NOT NULL CHECK(length(account)<=1024),
  model TEXT NOT NULL CHECK(length(model)<=256),
  kind TEXT CHECK(kind IN ('usage','rate','capacity')),
  scope TEXT CHECK(scope IN ('account','model')),
  name TEXT NOT NULL DEFAULT '' CHECK(length(name)<=128),
  resets_at TEXT,
  source TEXT CHECK(length(source) BETWEEN 1 AND 32),
  detail TEXT NOT NULL DEFAULT '' CHECK(length(detail)<=512),
  attempt_id TEXT,
  seen_at TEXT,
  seen_attempt INTEGER,
  seen_seq INTEGER,
  responded_by TEXT,
  responded_at TEXT,
  responded_attempt INTEGER,
  responded_seq INTEGER,
  updated_at TEXT NOT NULL,
  home TEXT CHECK(home IS NULL OR length(home) BETWEEN 1 AND 1024),
  PRIMARY KEY(provider, account, model),
  CHECK((kind IS NULL)=(scope IS NULL) AND (kind IS NULL)=(source IS NULL) AND (kind IS NULL)=(attempt_id IS NULL) AND (kind IS NULL)=(seen_at IS NULL) AND (kind IS NULL)=(seen_attempt IS NULL) AND (kind IS NULL)=(seen_seq IS NULL)),
  CHECK((responded_by IS NULL)=(responded_at IS NULL) AND (responded_by IS NULL)=(responded_attempt IS NULL) AND (responded_by IS NULL)=(responded_seq IS NULL)),
  CHECK(kind IS NOT NULL OR responded_by IS NOT NULL)
);
CREATE TABLE questions (
  sequence INTEGER PRIMARY KEY AUTOINCREMENT,
  id TEXT NOT NULL UNIQUE,
  session_id TEXT NOT NULL REFERENCES sessions(id),
  host_id TEXT NOT NULL,
  task_id TEXT NOT NULL REFERENCES tasks(id),
  attempt_id TEXT NOT NULL REFERENCES attempts(id),
  mode TEXT NOT NULL CHECK(mode IN ('form','url','')),
  message TEXT NOT NULL,
  url TEXT NOT NULL DEFAULT '',
  request TEXT NOT NULL CHECK(json_valid(request)),
  secret_fields TEXT NOT NULL DEFAULT '[]' CHECK(json_valid(secret_fields)),
  outside_turn INTEGER NOT NULL DEFAULT 0 CHECK(outside_turn IN (0,1)),
  state TEXT NOT NULL CHECK(state IN ('pending','answered','withdrawn','completed','lost','refused')),
  refusal TEXT NOT NULL DEFAULT '' CHECK(length(refusal)<=4096),
  escalated INTEGER NOT NULL DEFAULT 0 CHECK(escalated IN (0,1)),
  escalation_reason TEXT,
  action TEXT CHECK(action IN ('accept','decline','cancel')),
  content TEXT CHECK(content IS NULL OR json_valid(content)),
  secret TEXT CHECK(secret IS NULL OR json_valid(secret)),
  answer_digest TEXT,
  answered_by TEXT CHECK(answered_by IN ('agent','owner','cancel')),
  reason TEXT,
  relayed INTEGER NOT NULL DEFAULT 0 CHECK(relayed IN (0,1)),
  outcome TEXT,
  outcome_by TEXT,
  waited_ms INTEGER,
  created_at TEXT NOT NULL,
  answered_at TEXT,
  device_id TEXT REFERENCES devices(id),
  summary TEXT CHECK(summary IS NULL OR length(summary) BETWEEN 1 AND 1024),
  UNIQUE(session_id, host_id),
  CHECK((action IS NULL) = (answered_by IS NULL))
);
CREATE INDEX questions_task ON questions(task_id, state);
-- cancel_by is the originator that asked first for the cancel (the task's
-- route then), NULL for the owner. cancel_close is the reason of that
-- originator's cancel with close, which a later request of it may add;
-- cancel_closed is the close's outcome once the cancel completed
-- (CloseOutcome).
CREATE TABLE tasks (
  sequence INTEGER PRIMARY KEY AUTOINCREMENT,
  id TEXT NOT NULL UNIQUE,
  context_id TEXT NOT NULL REFERENCES contexts(id),
  originator TEXT NOT NULL CHECK(length(originator) BETWEEN 1 AND 256),
  request_key TEXT NOT NULL CHECK(length(request_key) BETWEEN 1 AND 256),
  request_digest TEXT NOT NULL,
  profile TEXT NOT NULL,
  cwd TEXT NOT NULL,
  brief TEXT NOT NULL CHECK(length(brief) BETWEEN 1 AND 262144),
  state TEXT NOT NULL CHECK(state IN ('submitted','working','input-required','completed','failed','canceled','rejected')),
  reason TEXT CHECK(reason IN ('approval','question','no-report','owner-resolution')),
  cancel_requested INTEGER NOT NULL DEFAULT 0 CHECK(cancel_requested IN (0,1)),
  generation INTEGER NOT NULL DEFAULT 0 CHECK(generation>=0),
  current_attempt TEXT REFERENCES attempts(id),
  created_at TEXT NOT NULL,
  updated_at TEXT NOT NULL,
  route TEXT CHECK(route IS NULL OR length(route) BETWEEN 1 AND 256),
  route_version INTEGER NOT NULL DEFAULT 1 CHECK(route_version>=1),
  cancel_basis TEXT CHECK(cancel_basis IS NULL OR cancel_basis IN ('confirmed','closed-without-stop-evidence')),
  title TEXT NOT NULL DEFAULT '' CHECK(length(title)<=256),
  start TEXT NOT NULL DEFAULT 'now' CHECK(start IN ('now','workspaceIdle')),
  options TEXT NOT NULL DEFAULT '{}' CHECK(json_valid(options)),
  version INTEGER NOT NULL DEFAULT 1 CHECK(version>=1),
  latest_plan TEXT CHECK(latest_plan IS NULL OR (json_valid(latest_plan) AND length(CAST(latest_plan AS BLOB))<=16384)),
  plan_revision INTEGER NOT NULL DEFAULT 0,
  cancel_by TEXT CHECK(cancel_by IS NULL OR length(cancel_by) BETWEEN 1 AND 256),
  cancel_close TEXT CHECK(cancel_close IS NULL OR length(cancel_close) BETWEEN 1 AND 4096),
  cancel_closed TEXT CHECK(cancel_closed IS NULL OR cancel_closed IN ('closed','other-route','waits','not-last')),
  UNIQUE(originator, request_key),
  CHECK((state='input-required') = (reason IS NOT NULL))
);
CREATE INDEX tasks_context ON tasks(context_id, state, sequence);
CREATE INDEX tasks_originator ON tasks(originator, sequence);
CREATE INDEX tasks_holder ON tasks(COALESCE(route,originator), sequence);
-- The delegation read: tasks by creation time. It holds every column the
-- read takes: state and current_attempt follow the brief in the row, and a
-- long brief is in overflow pages that a read of a later column loads
-- (2,000 tasks with briefs of 8 KB: 12.8 ms without the columns, 3.5 ms
-- with them).
CREATE INDEX tasks_created ON tasks(created_at,id,context_id,profile,state,current_attempt);
-- A holder's open tasks, oldest first (openTasksSelect).
CREATE INDEX tasks_open_holder ON tasks(COALESCE(route,originator), sequence) WHERE state IN ('submitted','working','input-required');
-- The window searches of keyless repeats by their filter and creation time,
-- here and on messages, message_settings, peer_messages and workspaces: a
-- search reads only the matching rows of its window (200,000 tasks of one
-- originator: 120 ms without the index, 0.5 ms with it).
CREATE INDEX tasks_recent ON tasks(originator, request_digest, created_at);
CREATE TABLE adjust_revisions (
  context_id TEXT NOT NULL REFERENCES contexts(id),
  revision INTEGER NOT NULL CHECK(revision>0),
  adjust TEXT NOT NULL CHECK(json_valid(adjust)),
  PRIMARY KEY(context_id,revision)
);
-- admin_inode and branch_repository_inode are inodes without the device
-- number, which changes when the volume is mounted again; the path beside
-- each still tells a directory made again there. branch_tip is the branch a
-- cleanup kept for a later look.
CREATE TABLE workspaces (
  id TEXT PRIMARY KEY,
  kind TEXT NOT NULL DEFAULT 'worktree' CHECK(kind IN ('worktree','directory')),
  name TEXT NOT NULL CHECK(length(name) BETWEEN 1 AND 48 AND name NOT GLOB '*[^a-z0-9-]*'),
  title TEXT NOT NULL DEFAULT '' CHECK(length(title)<=256),
  repo TEXT NOT NULL CHECK(substr(repo,1,1)='/'),
  subdir TEXT NOT NULL DEFAULT '',
  base TEXT NOT NULL CHECK(length(base)<=256 AND (kind='directory' OR length(base)>=1)),
  base_ref TEXT NOT NULL DEFAULT '',
  base_commit TEXT NOT NULL CHECK(kind='directory' OR length(base_commit) BETWEEN 40 AND 64),
  branch TEXT NOT NULL,
  root TEXT NOT NULL CHECK(substr(root,1,1)='/'),
  path TEXT NOT NULL CHECK(substr(path,1,1)='/'),
  state TEXT NOT NULL CHECK(state IN ('pending','ready','cleaning','removed','kept','closed')),
  admin_dir TEXT NOT NULL DEFAULT '',
  admin_inode INTEGER NOT NULL DEFAULT 0 CHECK(state<>'ready' OR kind='directory' OR (admin_dir<>'' AND admin_inode<>0)),
  detail TEXT NOT NULL DEFAULT '',
  created_by TEXT NOT NULL DEFAULT '' CHECK(length(created_by)<=256),
  request_key TEXT CHECK(request_key IS NULL OR length(request_key) BETWEEN 1 AND 256),
  request_digest TEXT,
  force INTEGER NOT NULL DEFAULT 0 CHECK(force IN (0,1)),
  created_at TEXT NOT NULL,
  updated_at TEXT NOT NULL,
  include TEXT NOT NULL DEFAULT '' CHECK(length(include)<=4096),
  setup TEXT NOT NULL DEFAULT '' CHECK(setup IN ('','none','running','ok','failed','timed_out','stopped','interrupted')),
  setup_detail TEXT NOT NULL DEFAULT '' CHECK(length(setup_detail)<=1024),
  setup_millis INTEGER NOT NULL DEFAULT 0 CHECK(setup_millis>=0),
  setup_log TEXT NOT NULL DEFAULT '' CHECK(length(setup_log)<=4096),
  setup_tail TEXT NOT NULL DEFAULT '' CHECK(length(setup_tail)<=4096),
  setup_source TEXT NOT NULL DEFAULT '' CHECK(setup_source IN ('','commit','main_checkout')),
  branch_tip TEXT NOT NULL DEFAULT '' CHECK(branch_tip='' OR (state='removed' AND kind='worktree' AND length(branch_tip) BETWEEN 40 AND 64)),
  branch_repository TEXT NOT NULL DEFAULT '' CHECK((branch_tip='')=(branch_repository='') AND length(branch_repository)<=4096),
  branch_repository_inode INTEGER NOT NULL DEFAULT 0 CHECK((branch_tip='')=(branch_repository_inode=0)),
  CHECK(kind='worktree' OR (state IN ('ready','cleaning','closed') AND base='' AND base_commit='' AND branch='' AND admin_dir='' AND force=0)),
  CHECK((request_key IS NULL)=(request_digest IS NULL))
);
CREATE UNIQUE INDEX workspaces_name ON workspaces(name) WHERE state NOT IN ('removed','closed');
CREATE UNIQUE INDEX workspaces_path ON workspaces(path) WHERE state NOT IN ('removed','closed') AND kind='worktree';
CREATE UNIQUE INDEX workspaces_request ON workspaces(created_by, request_key) WHERE request_key IS NOT NULL;
CREATE INDEX workspaces_branch_look ON workspaces(branch_repository) WHERE branch_tip<>'';
-- Closed workspaces keep their rows, so a creator's keyed history grows:
-- its window search has its own index beside the unique key index.
CREATE INDEX workspaces_recent ON workspaces(created_by, request_digest, created_at) WHERE request_key IS NOT NULL;
-- push_seq is the number of the device's last applied push write; it
-- orders the Live Activity writes too, whose columns are NULL without an
-- activity.
CREATE TABLE devices (
  id TEXT PRIMARY KEY CHECK(length(id) BETWEEN 8 AND 64),
  name TEXT NOT NULL CHECK(length(name) BETWEEN 1 AND 128),
  created_at TEXT NOT NULL,
  used_at TEXT NOT NULL,
  revoked_at TEXT,
  relay_key TEXT CHECK(relay_key IS NULL OR length(relay_key)=64),
  deleted_at TEXT,
  push_token TEXT CHECK(push_token IS NULL OR length(push_token) BETWEEN 64 AND 400),
  push_env TEXT CHECK(push_env IS NULL OR push_env IN ('production','sandbox')),
  push_at TEXT CHECK(push_at IS NULL OR length(push_at) BETWEEN 1 AND 64),
  push_seq INTEGER NOT NULL DEFAULT 0 CHECK(push_seq BETWEEN 0 AND 9007199254740992),
  activity_token TEXT CHECK(activity_token IS NULL OR length(activity_token) BETWEEN 64 AND 400),
  activity_env TEXT CHECK(activity_env IS NULL OR activity_env IN ('production','sandbox')),
  activity_id TEXT CHECK(activity_id IS NULL OR length(activity_id) BETWEEN 1 AND 64),
  activity_at TEXT CHECK(activity_at IS NULL OR length(activity_at) BETWEEN 1 AND 64)
);
CREATE UNIQUE INDEX devices_relay_key ON devices(relay_key);
CREATE TABLE enrollments (
  code_hash TEXT PRIMARY KEY CHECK(length(code_hash)=64),
  name TEXT NOT NULL CHECK(length(name) BETWEEN 1 AND 128),
  created_at TEXT NOT NULL,
  expires_at TEXT NOT NULL,
  used_at TEXT,
  device_id TEXT REFERENCES devices(id)
);
-- item_at is when the input was found in, or marked for, its item.
CREATE TABLE owner_inputs (
  id TEXT PRIMARY KEY,
  key TEXT NOT NULL UNIQUE CHECK(length(key) BETWEEN 1 AND 256),
  device_id TEXT REFERENCES devices(id),
  recipient TEXT NOT NULL REFERENCES agents(handle),
  originator TEXT NOT NULL CHECK(length(originator) BETWEEN 1 AND 256),
  body TEXT NOT NULL CHECK(length(CAST(body AS BLOB)) BETWEEN 1 AND 16384),
  state TEXT NOT NULL CHECK(state IN ('recorded','unknown','delivered','refused')),
  reason TEXT NOT NULL DEFAULT '' CHECK(length(reason)<=1024),
  created_at TEXT NOT NULL,
  updated_at TEXT NOT NULL,
  timing TEXT NOT NULL DEFAULT '' CHECK(timing IN ('','queue','steer','interrupt')),
  turn_id TEXT NOT NULL DEFAULT '',
  item_at TEXT CHECK(item_at IS NULL OR length(item_at) BETWEEN 1 AND 64)
);
CREATE INDEX owner_inputs_pending ON owner_inputs(originator,state,created_at);
CREATE TABLE message_settings (
  sequence INTEGER PRIMARY KEY AUTOINCREMENT,
  originator TEXT NOT NULL CHECK(length(originator) BETWEEN 1 AND 256),
  request_key TEXT NOT NULL CHECK(length(request_key) BETWEEN 1 AND 256),
  task_id TEXT NOT NULL REFERENCES tasks(id),
  message_id TEXT UNIQUE REFERENCES messages(id),
  settings TEXT NOT NULL CHECK(length(settings) BETWEEN 2 AND 2048),
  created_at TEXT NOT NULL,
  UNIQUE(originator, request_key)
);
CREATE INDEX message_settings_recent ON message_settings(originator, task_id, created_at);
CREATE TABLE federation (
  id INTEGER PRIMARY KEY CHECK(id=1),
  machine_id TEXT NOT NULL CHECK(length(machine_id)=36),
  history_epoch TEXT NOT NULL CHECK(length(history_epoch)=36),
  restored_at TEXT,
  start_count INTEGER NOT NULL DEFAULT 0 CHECK(start_count>=0),
  key_fingerprint TEXT NOT NULL DEFAULT '' CHECK(key_fingerprint='' OR length(key_fingerprint)=64),
  owner_revision INTEGER NOT NULL DEFAULT 1 CHECK(owner_revision>=1),
  owner_seen_wall INTEGER NOT NULL DEFAULT 0 CHECK(owner_seen_wall>=0),
  owner_seen_count INTEGER NOT NULL DEFAULT 0 CHECK(owner_seen_count>=0)
);
CREATE TABLE invitations (
  id TEXT PRIMARY KEY CHECK(length(id) BETWEEN 8 AND 64),
  secret_hash TEXT NOT NULL UNIQUE CHECK(length(secret_hash)=64),
  name TEXT NOT NULL CHECK(length(name) BETWEEN 1 AND 32),
  scopes TEXT NOT NULL,
  created_at TEXT NOT NULL,
  expires_at TEXT NOT NULL,
  used_at TEXT,
  pairing_id TEXT,
  fingerprint TEXT,
  machine_id TEXT,
  grant_id TEXT REFERENCES grants(id),
  back_of TEXT REFERENCES machines(pairing_id),
  bound_machine_id TEXT CHECK(bound_machine_id IS NULL OR length(bound_machine_id)=36),
  answered_at TEXT,
  last_error TEXT NOT NULL DEFAULT '',
  CHECK((used_at IS NULL) = (grant_id IS NULL))
);
CREATE UNIQUE INDEX invitations_back ON invitations(back_of) WHERE back_of IS NOT NULL;
-- typed_addresses is an array of objects: url, and dial when the owner gave
-- an IP to dial, in the order given.
CREATE TABLE machines (
  pairing_id TEXT PRIMARY KEY CHECK(length(pairing_id) BETWEEN 8 AND 64),
  name TEXT NOT NULL CHECK(length(name) BETWEEN 1 AND 32),
  machine_id TEXT NOT NULL CHECK(length(machine_id)=36),
  address TEXT NOT NULL CHECK(length(address) BETWEEN 1 AND 300),
  pin TEXT NOT NULL CHECK(length(pin)=64),
  fingerprint TEXT NOT NULL UNIQUE CHECK(length(fingerprint)=64),
  code_hash TEXT NOT NULL UNIQUE CHECK(length(code_hash)=64),
  state TEXT NOT NULL CHECK(state IN ('pairing','active','failed','revoked','removed')),
  reason TEXT NOT NULL DEFAULT '',
  grant_id TEXT NOT NULL DEFAULT '',
  scopes TEXT NOT NULL DEFAULT '{}',
  accepted_epoch TEXT NOT NULL DEFAULT '',
  last_error TEXT NOT NULL DEFAULT '',
  created_at TEXT NOT NULL,
  updated_at TEXT NOT NULL,
  direction TEXT NOT NULL DEFAULT 'out' CHECK(direction IN ('out','back')),
  back_address TEXT NOT NULL DEFAULT '' CHECK(length(back_address)<=300),
  back_scopes TEXT NOT NULL DEFAULT '{"projects":[],"view":true}',
  typed_addresses TEXT NOT NULL DEFAULT '[]' CHECK(json_valid(typed_addresses) AND json_type(typed_addresses)='array' AND json_array_length(typed_addresses)<=8 AND length(typed_addresses)<=4096)
);
CREATE UNIQUE INDEX machines_name ON machines(name) WHERE state<>'removed';
CREATE TABLE remote_contexts (
  machine_id TEXT NOT NULL CHECK(length(machine_id)=36),
  context_id TEXT NOT NULL CHECK(length(context_id) BETWEEN 1 AND 256),
  pairing_id TEXT NOT NULL REFERENCES machines(pairing_id),
  originator TEXT NOT NULL CHECK(length(originator) BETWEEN 1 AND 256),
  created_at TEXT NOT NULL,
  PRIMARY KEY(machine_id, context_id)
);
CREATE TABLE remote_tasks (
  machine_id TEXT NOT NULL,
  task_id TEXT NOT NULL CHECK(length(task_id) BETWEEN 1 AND 256),
  context_id TEXT NOT NULL,
  forward_id TEXT NOT NULL UNIQUE REFERENCES forwards(id),
  epoch TEXT NOT NULL CHECK(length(epoch)=36),
  version INTEGER NOT NULL CHECK(version>=1),
  detail TEXT NOT NULL CHECK(json_valid(detail)),
  confirmed_at TEXT NOT NULL,
  PRIMARY KEY(machine_id, task_id),
  FOREIGN KEY(machine_id, context_id) REFERENCES remote_contexts(machine_id, context_id)
);
CREATE INDEX remote_tasks_id ON remote_tasks(task_id);
CREATE TABLE link_exports (
  grant_id TEXT NOT NULL,
  epoch TEXT NOT NULL CHECK(length(epoch)=36),
  sequence INTEGER NOT NULL CHECK(sequence>=1),
  notice_id TEXT NOT NULL UNIQUE REFERENCES notices(id),
  PRIMARY KEY(grant_id, epoch, sequence)
);
CREATE TABLE link_acks (
  grant_id TEXT NOT NULL,
  epoch TEXT NOT NULL CHECK(length(epoch)=36),
  sequence INTEGER NOT NULL CHECK(sequence>=0),
  updated_at TEXT NOT NULL,
  PRIMARY KEY(grant_id, epoch)
);
CREATE TABLE link_cursors (
  pairing_id TEXT NOT NULL REFERENCES machines(pairing_id),
  epoch TEXT NOT NULL CHECK(length(epoch)=36),
  sequence INTEGER NOT NULL CHECK(sequence>=0),
  updated_at TEXT NOT NULL,
  PRIMARY KEY(pairing_id, epoch)
);
CREATE TABLE remote_reports (
  machine_id TEXT NOT NULL,
  task_id TEXT NOT NULL,
  attempt_id TEXT NOT NULL CHECK(length(attempt_id) BETWEEN 1 AND 256),
  version INTEGER NOT NULL CHECK(version>=1),
  report TEXT NOT NULL CHECK(json_valid(report)),
  PRIMARY KEY(machine_id, attempt_id),
  FOREIGN KEY(machine_id, task_id) REFERENCES remote_tasks(machine_id, task_id)
);
-- task_message is the task message that carries a copy of this one.
CREATE TABLE peer_messages (
  sequence INTEGER PRIMARY KEY AUTOINCREMENT,
  id TEXT NOT NULL UNIQUE,
  request_key TEXT NOT NULL CHECK(length(request_key) BETWEEN 1 AND 256),
  sender TEXT NOT NULL CHECK(length(sender) BETWEEN 1 AND 256),
  to_text TEXT NOT NULL CHECK(length(to_text) BETWEEN 1 AND 256),
  recipient TEXT NOT NULL CHECK(length(recipient) BETWEEN 1 AND 256),
  thread_id TEXT NOT NULL REFERENCES threads(id),
  reply_to TEXT CHECK(reply_to IS NULL OR length(reply_to) BETWEEN 1 AND 256),
  body TEXT NOT NULL CHECK(length(CAST(body AS BLOB)) BETWEEN 1 AND 16384),
  delivery TEXT NOT NULL CHECK(delivery IN ('queue','steer','interrupt')),
  hop INTEGER NOT NULL CHECK(hop>=1),
  state TEXT NOT NULL CHECK(state IN ('queued','delivered','acked','undeliverable','refused')),
  created_at TEXT NOT NULL,
  updated_at TEXT NOT NULL,
  mode TEXT NOT NULL DEFAULT 'queue' CHECK(mode IN ('queue','steer','interrupt')),
  turn_id TEXT CHECK(turn_id IS NULL OR length(turn_id) BETWEEN 1 AND 256),
  control TEXT NOT NULL DEFAULT '' CHECK(control IN ('','resolving','pending','sending','ended','stale')),
  delivery_note TEXT CHECK(delivery_note IS NULL OR length(delivery_note)<=1024),
  remote TEXT CHECK(remote IS NULL OR remote IN ('to','from')),
  machine TEXT CHECK(machine IS NULL OR length(machine) BETWEEN 1 AND 64),
  remote_handle TEXT CHECK(remote_handle IS NULL OR length(remote_handle) BETWEEN 1 AND 256),
  remote_name TEXT CHECK(remote_name IS NULL OR length(remote_name)<=512),
  schedule_id TEXT REFERENCES schedules(id),
  table_id TEXT REFERENCES tables(id),
  table_dir TEXT CHECK(table_dir IS NULL OR table_dir IN ('to','from')),
  table_party TEXT CHECK(table_party IS NULL OR length(table_party) BETWEEN 1 AND 256),
  table_party_name TEXT CHECK(table_party_name IS NULL OR length(table_party_name)<=256),
  table_person TEXT CHECK(table_person IS NULL OR length(table_person)<=40),
  ask_task TEXT REFERENCES tasks(id),
  queued_at TEXT CHECK(queued_at IS NULL OR length(queued_at) BETWEEN 1 AND 64),
  task_message TEXT REFERENCES messages(id),
  UNIQUE(sender, request_key),
  CHECK((remote IS NULL) = (machine IS NULL) AND (remote IS NULL) = (remote_handle IS NULL)),
  CHECK(remote IS NOT NULL OR state<>'refused')
);
CREATE INDEX peer_messages_recipient ON peer_messages(recipient, state);
CREATE INDEX peer_messages_sender ON peer_messages(sender, sequence);
CREATE INDEX peer_messages_table ON peer_messages(table_id) WHERE table_id IS NOT NULL;
CREATE INDEX peer_messages_ask ON peer_messages(ask_task) WHERE ask_task IS NOT NULL;
-- Exactly the rows the resolver reads, so its read walks a nearly empty
-- index. A copy to another machine keeps control resolving after it is
-- refused or sent (that machine decides); it is not in the index.
CREATE INDEX peer_messages_resolving ON peer_messages(sequence) WHERE state='queued' AND mode='queue' AND control='resolving' AND remote IS NOT 'to';
CREATE INDEX peer_messages_recent ON peer_messages(sender, created_at);
CREATE TABLE receipts (
  grant_id TEXT NOT NULL REFERENCES grants(id),
  request_key TEXT NOT NULL CHECK(length(request_key) BETWEEN 1 AND 256),
  kind TEXT NOT NULL CHECK(kind IN ('delegate','message','cancel','accept','settle','pairback','send')),
  digest TEXT NOT NULL,
  outcome TEXT NOT NULL CHECK(outcome IN ('committed','refused')),
  task_id TEXT REFERENCES tasks(id),
  pairing_id TEXT REFERENCES machines(pairing_id),
  epoch TEXT NOT NULL CHECK(length(epoch)=36),
  created_at TEXT NOT NULL,
  message_id TEXT REFERENCES peer_messages(id),
  PRIMARY KEY(grant_id, request_key),
  CHECK((outcome='committed') = (task_id IS NOT NULL OR pairing_id IS NOT NULL OR message_id IS NOT NULL)),
  CHECK((kind='pairback') = (pairing_id IS NOT NULL)),
  CHECK((kind='send') = (message_id IS NOT NULL)),
  CHECK((task_id IS NOT NULL) + (pairing_id IS NOT NULL) + (message_id IS NOT NULL) <= 1),
  CHECK((kind='settle') = (outcome='refused'))
);
-- The scope origin is kept by reference: origin_grant, origin_context.
CREATE TABLE forwards (
  id TEXT PRIMARY KEY CHECK(length(id)=36),
  pairing_id TEXT NOT NULL REFERENCES machines(pairing_id),
  machine_id TEXT NOT NULL CHECK(length(machine_id)=36),
  originator TEXT NOT NULL CHECK(length(originator) BETWEEN 1 AND 256),
  request_key TEXT CHECK(request_key IS NULL OR length(request_key) BETWEEN 1 AND 256),
  kind TEXT NOT NULL CHECK(kind IN ('delegate','message','cancel','accept','send')),
  digest TEXT NOT NULL CHECK(length(digest)=64),
  epoch TEXT NOT NULL CHECK(length(epoch)=36),
  state TEXT NOT NULL CHECK(state IN ('queued','sending','unknown','committed','refused')),
  reason TEXT NOT NULL DEFAULT '',
  task_id TEXT,
  created_at TEXT NOT NULL,
  updated_at TEXT NOT NULL,
  answer TEXT NOT NULL DEFAULT '' CHECK(answer='' OR json_valid(answer)),
  message_id TEXT UNIQUE REFERENCES peer_messages(id),
  request TEXT NOT NULL DEFAULT '' CHECK(request='' OR (kind='message' AND state IN ('queued','sending') AND json_valid(request))),
  origin_grant TEXT NOT NULL DEFAULT '',
  origin_context TEXT NOT NULL DEFAULT '',
  UNIQUE(originator, request_key),
  CHECK(CASE kind WHEN 'delegate' THEN (state='committed') = (task_id IS NOT NULL) AND message_id IS NULL WHEN 'send' THEN task_id IS NULL AND message_id IS NOT NULL AND request_key IS NULL ELSE task_id IS NOT NULL AND message_id IS NULL END),
  CHECK(state<>'queued' OR kind IN ('send','message'))
);
CREATE INDEX forwards_digest ON forwards(originator, digest);
CREATE INDEX forwards_line ON forwards(pairing_id) WHERE state IN ('queued','sending','unknown');
CREATE TABLE imported_notices (
  machine_id TEXT NOT NULL CHECK(length(machine_id)=36),
  notice_id TEXT NOT NULL CHECK(length(notice_id) BETWEEN 1 AND 64),
  pairing_id TEXT NOT NULL REFERENCES machines(pairing_id),
  epoch TEXT NOT NULL CHECK(length(epoch)=36),
  sequence INTEGER NOT NULL CHECK(sequence>=1),
  kind TEXT NOT NULL CHECK(length(kind) BETWEEN 1 AND 32),
  task_id TEXT CHECK(task_id IS NULL OR length(task_id) BETWEEN 1 AND 256),
  context_id TEXT NOT NULL,
  attempt_id TEXT NOT NULL,
  approval_id TEXT NOT NULL,
  question_id TEXT NOT NULL,
  outcome TEXT NOT NULL CHECK(outcome IN ('delivered','unmatched','frozen','applied')),
  local_notice_id TEXT UNIQUE REFERENCES notices(id),
  created_at TEXT NOT NULL,
  imported_at TEXT NOT NULL,
  digest TEXT NOT NULL CHECK(length(digest)=64),
  message_id TEXT CHECK(message_id IS NULL OR length(message_id) BETWEEN 1 AND 64),
  PRIMARY KEY(machine_id, notice_id),
  UNIQUE(pairing_id, epoch, sequence),
  CHECK((task_id IS NULL) <> (message_id IS NULL)),
  CHECK(outcome<>'delivered' OR local_notice_id IS NOT NULL),
  CHECK(outcome IN ('delivered','applied') OR local_notice_id IS NULL)
);
CREATE TABLE owner_stops (
  id TEXT PRIMARY KEY,
  key TEXT NOT NULL UNIQUE CHECK(length(key) BETWEEN 1 AND 256),
  device_id TEXT REFERENCES devices(id),
  recipient TEXT NOT NULL REFERENCES agents(handle),
  originator TEXT NOT NULL CHECK(length(originator) BETWEEN 1 AND 256),
  turn_id TEXT NOT NULL CHECK(length(turn_id) BETWEEN 1 AND 256),
  state TEXT NOT NULL CHECK(state IN ('recorded','unknown','ended','refused')),
  reason TEXT NOT NULL DEFAULT '' CHECK(length(reason)<=1024),
  created_at TEXT NOT NULL,
  updated_at TEXT NOT NULL
);
CREATE INDEX owner_stops_pending ON owner_stops(originator,state,created_at);
CREATE TABLE repo_bases (
  repository TEXT PRIMARY KEY CHECK(length(repository) BETWEEN 1 AND 4096),
  ref TEXT NOT NULL CHECK(length(ref) BETWEEN 1 AND 256),
  set_by TEXT NOT NULL CHECK(length(set_by) BETWEEN 1 AND 256),
  set_at TEXT NOT NULL
);
CREATE TABLE relay_key_requests (
  id TEXT PRIMARY KEY CHECK(length(id) BETWEEN 8 AND 64),
  relay_key TEXT NOT NULL UNIQUE CHECK(length(relay_key)=64),
  device_id TEXT UNIQUE REFERENCES devices(id),
  code_hash TEXT UNIQUE REFERENCES enrollments(code_hash),
  created_at TEXT NOT NULL,
  expires_at TEXT NOT NULL,
  confirmed_at TEXT,
  CHECK((device_id IS NULL) <> (code_hash IS NULL))
);
-- read_route is the routing version at which the session's own notices read
-- returned the notice, NULL until one did.
CREATE TABLE notices (
  sequence INTEGER PRIMARY KEY AUTOINCREMENT,
  id TEXT NOT NULL UNIQUE,
  originator TEXT NOT NULL,
  kind TEXT NOT NULL CHECK(kind IN ('result','update','idle','interrupted','uncertain','resolved','approval','question','canceled','message','undeliverable', 'sibling','assigned','cancelling','declined','dropped','state','schedule')),
  fact TEXT NOT NULL UNIQUE,
  task_id TEXT REFERENCES tasks(id),
  message_id TEXT REFERENCES peer_messages(id),
  attempt_id TEXT REFERENCES attempts(id),
  approval_id TEXT REFERENCES approvals(id),
  question_id TEXT REFERENCES questions(id),
  route_version INTEGER NOT NULL DEFAULT 1 CHECK(route_version>=1),
  created_at TEXT NOT NULL,
  acked_at TEXT,
  superseded_at TEXT,
  detail TEXT NOT NULL DEFAULT '' CHECK(length(detail)<=4096),
  handed_at TEXT,
  machine_id TEXT CHECK(machine_id IS NULL OR length(machine_id)=36),
  schedule_id TEXT REFERENCES schedules(id),
  read_route INTEGER,
  CHECK((task_id IS NOT NULL) + (message_id IS NOT NULL) + (machine_id IS NOT NULL) + (schedule_id IS NOT NULL) = 1),
  CHECK((message_id IS NOT NULL) = (kind IN ('message','undeliverable','state'))),
  CHECK((schedule_id IS NOT NULL) = (kind='schedule'))
);
CREATE INDEX notices_pending ON notices(originator, sequence) WHERE acked_at IS NULL AND superseded_at IS NULL;
CREATE INDEX notices_task ON notices(task_id) WHERE task_id IS NOT NULL;
CREATE INDEX notices_message ON notices(message_id) WHERE message_id IS NOT NULL;
CREATE INDEX notices_schedule ON notices(schedule_id) WHERE schedule_id IS NOT NULL;
CREATE TABLE schedules (
  sequence INTEGER PRIMARY KEY AUTOINCREMENT,
  id TEXT NOT NULL UNIQUE,
  name TEXT NOT NULL CHECK(length(name) BETWEEN 1 AND 80),
  route TEXT CHECK(route IS NULL OR length(route) BETWEEN 1 AND 256),
  route_version INTEGER NOT NULL DEFAULT 1 CHECK(route_version>=1),
  key_owner TEXT CHECK(key_owner IS NULL OR length(key_owner) BETWEEN 1 AND 256),
  set_by TEXT NOT NULL DEFAULT '' CHECK(length(set_by)<=256),
  target TEXT NOT NULL CHECK(target IN ('delegate','agent','task')),
  template TEXT NOT NULL DEFAULT '{}' CHECK(json_valid(template)),
  text TEXT NOT NULL DEFAULT '' CHECK(length(CAST(text AS BLOB))<=262144),
  handle TEXT CHECK(handle IS NULL OR length(handle) BETWEEN 1 AND 256),
  task_id TEXT REFERENCES tasks(id),
  cadence TEXT NOT NULL CHECK(json_valid(cadence)),
  tz TEXT NOT NULL CHECK(length(tz) BETWEEN 1 AND 64),
  start_at TEXT NOT NULL,
  until_at TEXT,
  max_runs INTEGER CHECK(max_runs IS NULL OR max_runs>=1),
  grace_ms INTEGER CHECK(grace_ms IS NULL OR grace_ms>=0),
  retain TEXT NOT NULL DEFAULT 'untilAccepted' CHECK(retain IN ('untilAccepted','closeOnEnd')),
  state TEXT NOT NULL CHECK(state IN ('active','paused','final-pending','ended')),
  end_reason TEXT NOT NULL DEFAULT '' CHECK(length(end_reason)<=64),
  next_due TEXT,
  cursor TEXT,
  last_admitted TEXT,
  runs INTEGER NOT NULL DEFAULT 0 CHECK(runs>=0),
  skips INTEGER NOT NULL DEFAULT 0 CHECK(skips>=0),
  manual_runs INTEGER NOT NULL DEFAULT 0 CHECK(manual_runs>=0),
  revision INTEGER NOT NULL DEFAULT 1 CHECK(revision>=1),
  created_at TEXT NOT NULL,
  updated_at TEXT NOT NULL,
  routine INTEGER NOT NULL DEFAULT 0 CHECK(routine IN (0,1)),
  CHECK((target='agent') = (handle IS NOT NULL) AND (target='task') = (task_id IS NOT NULL)),
  CHECK(target<>'delegate' OR (key_owner IS NOT NULL AND route IS NOT NULL)),
  CHECK((state IN ('ended','final-pending')) = (end_reason<>'')),
  CHECK(routine=0 OR target='task'),
  CHECK(routine=1 OR state<>'final-pending')
);
CREATE UNIQUE INDEX schedules_name ON schedules(COALESCE(route,''), name) WHERE state<>'ended';
CREATE INDEX schedules_due ON schedules(next_due) WHERE state IN ('active','final-pending');
CREATE INDEX schedules_task ON schedules(task_id) WHERE task_id IS NOT NULL;
CREATE UNIQUE INDEX schedules_routine ON schedules(task_id) WHERE routine=1 AND state<>'ended';
CREATE TABLE schedule_events (
  sequence INTEGER PRIMARY KEY AUTOINCREMENT,
  schedule_id TEXT NOT NULL REFERENCES schedules(id),
  kind TEXT NOT NULL CHECK(kind IN ('schedule.created','schedule.paused','schedule.resumed','schedule.edited','schedule.claimed','schedule.ended', 'schedule.fired','schedule.skipped','schedule.final-pending')),
  detail TEXT NOT NULL DEFAULT '' CHECK(length(detail)<=2048),
  created_at TEXT NOT NULL
);
CREATE INDEX schedule_events_schedule ON schedule_events(schedule_id, sequence);
CREATE TABLE schedule_occurrences (
  sequence INTEGER PRIMARY KEY AUTOINCREMENT,
  schedule_id TEXT NOT NULL REFERENCES schedules(id),
  due TEXT NOT NULL CHECK(length(due) BETWEEN 1 AND 64),
  outcome TEXT NOT NULL CHECK(outcome IN ('admitted','skipped')),
  reason TEXT NOT NULL DEFAULT '' CHECK(reason IN ('','busy','pending','approval','uncertain','missed','too-soon','gone','full','invalid')),
  detail TEXT NOT NULL DEFAULT '' CHECK(length(detail)<=2048),
  run INTEGER CHECK(run IS NULL OR run>=1),
  settled TEXT NOT NULL DEFAULT '' CHECK(settled IN ('','ended','delivered','acked','gone','dropped','settled')),
  task_id TEXT REFERENCES tasks(id),
  message_id TEXT REFERENCES messages(id),
  peer_message_id TEXT REFERENCES peer_messages(id),
  attempt_id TEXT REFERENCES attempts(id),
  count INTEGER NOT NULL DEFAULT 1 CHECK(count>=1),
  last_due TEXT NOT NULL,
  created_at TEXT NOT NULL,
  updated_at TEXT NOT NULL,
  UNIQUE(schedule_id, due),
  CHECK((outcome='admitted') = (run IS NOT NULL) AND (outcome='admitted') = (reason='')),
  CHECK(outcome='admitted' OR (settled='' AND task_id IS NULL AND message_id IS NULL AND peer_message_id IS NULL)),
  CHECK(outcome<>'admitted' OR (task_id IS NOT NULL) + (message_id IS NOT NULL) + (peer_message_id IS NOT NULL) = (due<>'initial'))
);
CREATE UNIQUE INDEX schedule_occurrences_open ON schedule_occurrences(schedule_id) WHERE outcome='admitted' AND settled='';
CREATE UNIQUE INDEX schedule_occurrences_run ON schedule_occurrences(schedule_id, run) WHERE outcome='admitted';
CREATE INDEX schedule_occurrences_task ON schedule_occurrences(task_id) WHERE task_id IS NOT NULL;
CREATE TABLE tables (
  id TEXT PRIMARY KEY CHECK(length(id)=36 AND id GLOB 'tbl_*'),
  role TEXT NOT NULL CHECK(role IN ('host','player')),
  name TEXT NOT NULL CHECK(length(name) BETWEEN 1 AND 40),
  host_key TEXT NOT NULL CHECK(length(host_key)=64),
  host_name TEXT NOT NULL CHECK(length(host_name) BETWEEN 1 AND 40),
  address TEXT NOT NULL DEFAULT '' CHECK(length(address)<=300 AND (role='player')=(address<>'')),
  self_name TEXT NOT NULL CHECK(length(self_name) BETWEEN 1 AND 40),
  expires_at TEXT NOT NULL DEFAULT '',
  created_at TEXT NOT NULL,
  contact_at TEXT NOT NULL DEFAULT ''
);
CREATE TABLE table_players (
  table_id TEXT NOT NULL REFERENCES tables(id) ON DELETE CASCADE,
  key TEXT NOT NULL CHECK(length(key)=64),
  name TEXT NOT NULL CHECK(length(name) BETWEEN 1 AND 40),
  joined_at TEXT NOT NULL,
  PRIMARY KEY(table_id, key)
);
CREATE TABLE table_invitations (
  id TEXT PRIMARY KEY,
  table_id TEXT NOT NULL REFERENCES tables(id) ON DELETE CASCADE,
  secret_hash TEXT NOT NULL UNIQUE CHECK(length(secret_hash)=64),
  reusable INTEGER NOT NULL CHECK(reusable IN (0,1)),
  uses INTEGER NOT NULL DEFAULT 0 CHECK(uses>=0),
  expires_at TEXT NOT NULL,
  created_at TEXT NOT NULL
);
CREATE INDEX table_invitations_table ON table_invitations(table_id);
CREATE TABLE table_kicked (
  table_id TEXT NOT NULL REFERENCES tables(id) ON DELETE CASCADE,
  key TEXT NOT NULL CHECK(length(key)=64),
  kicked_at TEXT NOT NULL,
  PRIMARY KEY(table_id, key)
);
CREATE TABLE table_seats (
  table_id TEXT NOT NULL REFERENCES tables(id) ON DELETE CASCADE,
  handle TEXT NOT NULL CHECK(length(handle) BETWEEN 1 AND 256),
  seated_at TEXT NOT NULL,
  PRIMARY KEY(table_id, handle)
);
-- terminated_at marks a subscription whose handle ended: the row stays, with
-- no delivery address, until the pusher has told the subscriber or given
-- up. terminated_id is the envelope's webhook-id, made once with the mark,
-- so every attempt and every daemon sends the same one.
CREATE TABLE channel_subscriptions (
  id TEXT PRIMARY KEY CHECK(length(id) BETWEEN 8 AND 64),
  grant_id TEXT NOT NULL REFERENCES grants(id),
  originator TEXT NOT NULL UNIQUE CHECK(length(originator) BETWEEN 1 AND 256),
  target TEXT NOT NULL CHECK(json_valid(target) AND length(target)<=8192),
  expires_at TEXT NOT NULL,
  last_push_at TEXT NOT NULL DEFAULT '',
  created_at TEXT NOT NULL,
  updated_at TEXT NOT NULL,
  terminated_at TEXT,
  terminated_id TEXT CHECK(terminated_id IS NULL OR (length(terminated_id)=47 AND substr(terminated_id,1,15)='msg_terminated_'))
);
CREATE INDEX channel_subscriptions_grant ON channel_subscriptions(grant_id);
CREATE TABLE owner_entries (
  key TEXT PRIMARY KEY CHECK(length(key) BETWEEN 1 AND 256),
  value TEXT CHECK(value IS NULL OR (json_valid(value) AND length(value)<=65536)),
  wall INTEGER NOT NULL CHECK(wall>=0),
  count INTEGER NOT NULL CHECK(count>=0),
  machine_id TEXT NOT NULL CHECK(length(machine_id)=36)
);
CREATE TABLE owner_conflicts (
  key TEXT PRIMARY KEY CHECK(length(key) BETWEEN 1 AND 256),
  mine TEXT CHECK(mine IS NULL OR json_valid(mine)),
  theirs TEXT CHECK(theirs IS NULL OR json_valid(theirs)),
  machine_id TEXT NOT NULL CHECK(length(machine_id)=36),
  at TEXT NOT NULL
);
-- handoff_key and handoff_request are an owner's handoff request, on the
-- retired session's row, so an exact repeat returns the recorded answer.
CREATE TABLE session_roles (
  session TEXT PRIMARY KEY CHECK(length(session) BETWEEN 1 AND 256),
  role TEXT NOT NULL CHECK(length(role) BETWEEN 1 AND 256),
  state TEXT NOT NULL CHECK(state IN ('bound','retired')),
  successor TEXT CHECK(successor IS NULL OR length(successor) BETWEEN 1 AND 256),
  bound_at TEXT NOT NULL,
  handoff_key TEXT CHECK(handoff_key IS NULL OR length(handoff_key) BETWEEN 1 AND 256),
  handoff_request TEXT CHECK(handoff_request IS NULL OR length(handoff_request) BETWEEN 1 AND 1024),
  CHECK((state='retired') = (successor IS NOT NULL)),
  CHECK(state='retired' OR session<>role)
);
CREATE UNIQUE INDEX session_roles_bound ON session_roles(role) WHERE state='bound';
-- A binding row by the native id in its key (bindingNative).
CREATE INDEX session_roles_native ON session_roles(substr(session,instr(session,':')+1));
CREATE UNIQUE INDEX session_roles_handoff ON session_roles(handoff_key) WHERE handoff_key IS NOT NULL;
-- declaration is NULL when none was recorded, here and in usage_items.
CREATE TABLE usage_turns (
  session_id TEXT NOT NULL CHECK(length(session_id) BETWEEN 1 AND 64),
  seq INTEGER NOT NULL CHECK(seq>=0),
  host_turn INTEGER NOT NULL CHECK(host_turn>=0),
  attempt_id TEXT CHECK(attempt_id IS NULL OR length(attempt_id) BETWEEN 1 AND 64),
  ended_at TEXT NOT NULL CHECK(length(ended_at) BETWEEN 1 AND 64),
  repository TEXT NOT NULL DEFAULT '' CHECK(length(repository)<=4096),
  provider TEXT NOT NULL DEFAULT '' CHECK(length(provider)<=64),
  account TEXT NOT NULL DEFAULT '' CHECK(length(account)<=1024),
  adapter TEXT NOT NULL DEFAULT '' CHECK(length(adapter)<=128),
  adapter_version TEXT NOT NULL DEFAULT '' CHECK(length(adapter_version)<=64),
  projection TEXT NOT NULL DEFAULT '' CHECK(length(projection)<=64),
  decoder TEXT NOT NULL DEFAULT '' CHECK(length(decoder)<=64),
  state TEXT NOT NULL CHECK(state IN ('reported','absent','unreadable','cut','not_captured')),
  reason TEXT NOT NULL DEFAULT '' CHECK(length(reason)<=64),
  source TEXT NOT NULL DEFAULT '' CHECK(source IN ('','model_usage','usage')),
  caveat TEXT NOT NULL DEFAULT '' CHECK(caveat IN ('','zero_or_missing')),
  partial TEXT NOT NULL DEFAULT '' CHECK(partial IN ('','subagents','nested_calls')),
  declaration INTEGER REFERENCES usage_declarations(id),
  PRIMARY KEY(session_id, seq)
) WITHOUT ROWID;
CREATE INDEX usage_turns_attempt ON usage_turns(attempt_id) WHERE attempt_id IS NOT NULL;
CREATE INDEX usage_turns_ended ON usage_turns(ended_at);
CREATE TABLE usage_tokens (
  session_id TEXT NOT NULL,
  seq INTEGER NOT NULL,
  model TEXT NOT NULL CHECK(length(model)<=128),
  use TEXT NOT NULL CHECK(length(use)<=32),
  model_from TEXT NOT NULL CHECK(model_from IN ('adapter','turn_end','unknown') AND (model_from='unknown') = (model='')),
  input INTEGER CHECK(input>=0),
  output INTEGER CHECK(output>=0),
  cache_read INTEGER CHECK(cache_read>=0),
  cache_write INTEGER CHECK(cache_write>=0),
  reasoning INTEGER CHECK(reasoning>=0),
  input_state TEXT NOT NULL CHECK(input_state IN ('reported','not_given','unreadable') AND (input_state='reported') = (input IS NOT NULL)),
  output_state TEXT NOT NULL CHECK(output_state IN ('reported','not_given','unreadable') AND (output_state='reported') = (output IS NOT NULL)),
  cache_read_state TEXT NOT NULL CHECK(cache_read_state IN ('reported','not_given','unreadable') AND (cache_read_state='reported') = (cache_read IS NOT NULL)),
  cache_write_state TEXT NOT NULL CHECK(cache_write_state IN ('reported','not_given','unreadable') AND (cache_write_state='reported') = (cache_write IS NOT NULL)),
  reasoning_state TEXT NOT NULL CHECK(reasoning_state IN ('reported','not_given','unreadable') AND (reasoning_state='reported') = (reasoning IS NOT NULL)),
  PRIMARY KEY(session_id, seq, model, use),
  FOREIGN KEY(session_id, seq) REFERENCES usage_turns(session_id, seq)
) WITHOUT ROWID;
-- since is the time from which usage capture is known to be on for this
-- ledger: its creation, or the time an older ledger was upgraded.
CREATE TABLE usage_capture (
  id INTEGER PRIMARY KEY CHECK(id=1),
  since TEXT NOT NULL CHECK(length(since) BETWEEN 1 AND 64)
);
-- home is the one the series' integration states (NULL: none stated).
CREATE TABLE usage_series (
  session TEXT PRIMARY KEY CHECK(length(session) BETWEEN 1 AND 256),
  harness TEXT NOT NULL CHECK(length(harness) BETWEEN 1 AND 64),
  role TEXT NOT NULL CHECK(length(role) BETWEEN 1 AND 256),
  repository TEXT NOT NULL DEFAULT '' CHECK(length(repository)<=4096),
  integration TEXT NOT NULL DEFAULT '' CHECK(length(integration)<=128),
  harness_version TEXT NOT NULL DEFAULT '' CHECK(length(harness_version)<=64),
  projection TEXT NOT NULL DEFAULT '' CHECK(length(projection)<=64),
  first_at TEXT CHECK(first_at IS NULL OR length(first_at) BETWEEN 1 AND 64),
  last_at TEXT CHECK(last_at IS NULL OR length(last_at) BETWEEN 1 AND 64),
  cut INTEGER NOT NULL DEFAULT 0 CHECK(cut>=0),
  unkeyed INTEGER NOT NULL DEFAULT 0 CHECK(unkeyed>=0),
  lost_at TEXT CHECK(lost_at IS NULL OR length(lost_at) BETWEEN 1 AND 64),
  created_at TEXT NOT NULL CHECK(length(created_at) BETWEEN 1 AND 64),
  home TEXT CHECK(home IS NULL OR length(home) BETWEEN 1 AND 1024)
) WITHOUT ROWID;
CREATE TABLE usage_items (
  seq INTEGER PRIMARY KEY AUTOINCREMENT,
  session TEXT NOT NULL REFERENCES usage_series(session),
  key TEXT NOT NULL CHECK(length(key) BETWEEN 1 AND 128),
  state TEXT NOT NULL CHECK(state IN ('recorded','unreadable','unattributed','refused')),
  reason TEXT NOT NULL DEFAULT '' CHECK(length(reason)<=64),
  agent TEXT NOT NULL DEFAULT '' CHECK(length(agent)<=128),
  turn TEXT NOT NULL DEFAULT '' CHECK(length(turn)<=128),
  observed_at TEXT CHECK(observed_at IS NULL OR length(observed_at) BETWEEN 1 AND 64),
  received_at TEXT NOT NULL CHECK(length(received_at) BETWEEN 1 AND 64),
  load TEXT NOT NULL DEFAULT '' CHECK(length(load)<=128),
  origin TEXT NOT NULL CHECK(origin IN ('call','spool')),
  decoder TEXT NOT NULL DEFAULT '' CHECK(length(decoder)<=64),
  source TEXT NOT NULL DEFAULT '' CHECK(source IN ('','model_usage','usage')),
  caveat TEXT NOT NULL DEFAULT '' CHECK(caveat IN ('','zero_or_missing')),
  partial TEXT NOT NULL DEFAULT '' CHECK(partial IN ('','subagents','nested_calls')),
  declaration INTEGER REFERENCES usage_declarations(id),
  UNIQUE(session, key)
);
CREATE INDEX usage_items_observed ON usage_items(observed_at);
CREATE INDEX usage_items_at ON usage_items(COALESCE(observed_at,received_at));
CREATE TABLE usage_item_tokens (
  item INTEGER NOT NULL REFERENCES usage_items(seq),
  model TEXT NOT NULL CHECK(length(model)<=128),
  use TEXT NOT NULL CHECK(length(use)<=32),
  model_from TEXT NOT NULL CHECK(model_from IN ('adapter','turn_end','unknown') AND (model_from='unknown') = (model='')),
  input INTEGER CHECK(input>=0),
  output INTEGER CHECK(output>=0),
  cache_read INTEGER CHECK(cache_read>=0),
  cache_write INTEGER CHECK(cache_write>=0),
  reasoning INTEGER CHECK(reasoning>=0),
  input_state TEXT NOT NULL CHECK(input_state IN ('reported','not_given','unreadable') AND (input_state='reported') = (input IS NOT NULL)),
  output_state TEXT NOT NULL CHECK(output_state IN ('reported','not_given','unreadable') AND (output_state='reported') = (output IS NOT NULL)),
  cache_read_state TEXT NOT NULL CHECK(cache_read_state IN ('reported','not_given','unreadable') AND (cache_read_state='reported') = (cache_read IS NOT NULL)),
  cache_write_state TEXT NOT NULL CHECK(cache_write_state IN ('reported','not_given','unreadable') AND (cache_write_state='reported') = (cache_write IS NOT NULL)),
  reasoning_state TEXT NOT NULL CHECK(reasoning_state IN ('reported','not_given','unreadable') AND (reasoning_state='reported') = (reasoning IS NOT NULL)),
  PRIMARY KEY(item, model, use)
) WITHOUT ROWID;
CREATE TABLE usage_lost (
  id INTEGER PRIMARY KEY CHECK(id=1),
  since TEXT NOT NULL CHECK(length(since) BETWEEN 1 AND 64)
);
CREATE TABLE pushes (
  device_id TEXT NOT NULL REFERENCES devices(id),
  item TEXT NOT NULL CHECK(length(item) BETWEEN 1 AND 256),
  kind TEXT NOT NULL CHECK(length(kind) BETWEEN 1 AND 32),
  state TEXT NOT NULL CHECK(state IN ('queued','sent','failed','expired','settled','dropped')),
  attempts INTEGER NOT NULL DEFAULT 0 CHECK(attempts>=0),
  apns_id TEXT NOT NULL DEFAULT '' CHECK(length(apns_id)<=36),
  status INTEGER NOT NULL DEFAULT 0,
  reason TEXT NOT NULL DEFAULT '' CHECK(length(reason)<=64),
  created_at TEXT NOT NULL CHECK(length(created_at) BETWEEN 1 AND 64),
  updated_at TEXT NOT NULL CHECK(length(updated_at) BETWEEN 1 AND 64),
  next_at TEXT NOT NULL CHECK(length(next_at) BETWEEN 1 AND 64),
  since TEXT NOT NULL CHECK(length(since) BETWEEN 1 AND 64),
  PRIMARY KEY(device_id, item)
) WITHOUT ROWID;
CREATE INDEX pushes_queued ON pushes(next_at) WHERE state='queued';
CREATE TABLE usage_declarations (
  id INTEGER PRIMARY KEY,
  not_counted TEXT NOT NULL CHECK(length(not_counted) BETWEEN 2 AND 1024),
  includes TEXT NOT NULL CHECK(length(includes) BETWEEN 2 AND 1024),
  model_unknown TEXT NOT NULL CHECK(length(model_unknown) BETWEEN 2 AND 1024),
  as_observed INTEGER NOT NULL CHECK(as_observed IN (0,1)),
  created_at TEXT NOT NULL CHECK(length(created_at) BETWEEN 1 AND 64),
  UNIQUE(not_counted, includes, model_unknown, as_observed)
);
-- harness is the plugin that the refused report named, '' for none known.
CREATE TABLE usage_spool_counts (
  reason TEXT NOT NULL CHECK(length(reason) BETWEEN 1 AND 64),
  harness TEXT NOT NULL DEFAULT '' CHECK(length(harness)<=64),
  count INTEGER NOT NULL CHECK(count>=0),
  PRIMARY KEY(reason, harness)
) WITHOUT ROWID;
-- The latest joined model response of each provider, home and model key.
CREATE TABLE joined_responses (
  provider TEXT NOT NULL CHECK(length(provider) BETWEEN 1 AND 64),
  home TEXT NOT NULL CHECK(length(home) BETWEEN 1 AND 1024),
  model TEXT NOT NULL CHECK(length(model)<=256),
  at TEXT NOT NULL CHECK(length(at) BETWEEN 1 AND 64),
  session TEXT NOT NULL CHECK(length(session) BETWEEN 1 AND 256),
  PRIMARY KEY(provider, home, model)
) WITHOUT ROWID;
-- seq is the write order, here and in usage_spool_seen: their trims keep
-- the newest by it, not by the time written, which goes back with the
-- clock.
CREATE TABLE usage_loads (
  seq INTEGER PRIMARY KEY AUTOINCREMENT,
  session TEXT NOT NULL CHECK(length(session) BETWEEN 1 AND 256),
  waiter TEXT NOT NULL CHECK(length(waiter) BETWEEN 1 AND 128),
  at TEXT NOT NULL CHECK(length(at) BETWEEN 1 AND 64),
  UNIQUE(session, waiter)
);
CREATE TABLE usage_spool_seen (
  seq INTEGER PRIMARY KEY AUTOINCREMENT,
  name TEXT NOT NULL UNIQUE CHECK(length(name) BETWEEN 1 AND 128),
  at TEXT NOT NULL CHECK(length(at) BETWEEN 1 AND 64)
);
-- The ordered membership of a swarm's parent task (docs/modules/swarm.md):
-- one row for each member context, immutable.
CREATE TABLE swarm_members (
  parent_task TEXT NOT NULL REFERENCES tasks(id),
  position INTEGER NOT NULL CHECK(position>=0),
  name TEXT NOT NULL CHECK(length(name) BETWEEN 1 AND 64 AND lower(name)<>'all'),
  role TEXT NOT NULL DEFAULT '' CHECK(length(role)<=4096),
  context_id TEXT NOT NULL UNIQUE REFERENCES contexts(id),
  finalizer INTEGER NOT NULL DEFAULT 0 CHECK(finalizer IN (0,1)),
  PRIMARY KEY(parent_task, position),
  UNIQUE(parent_task, name)
);
CREATE UNIQUE INDEX swarm_finalizer ON swarm_members(parent_task) WHERE finalizer=1;
-- The publication of a swarm parent's result: one for each parent, immutable
-- but for the parent's own acceptance, set once.
CREATE TABLE swarm_publications (
  parent_task TEXT PRIMARY KEY REFERENCES tasks(id),
  context_id TEXT NOT NULL REFERENCES contexts(id),
  attempt_id TEXT REFERENCES results(attempt_id),
  outcome TEXT NOT NULL CHECK(outcome IN ('succeeded','failed')),
  detail TEXT NOT NULL DEFAULT '' CHECK(length(detail)<=4096),
  created_at TEXT NOT NULL,
  accepted_at TEXT,
  CHECK(attempt_id IS NOT NULL OR outcome='failed'),
  CHECK(accepted_at IS NULL OR attempt_id IS NOT NULL)
);
-- One row for each use of an attached file, the only grant of access to it
-- (docs/modules/files.md); live while ended_at is NULL. Its owner is the item
-- that carries the file: a brief (task id), a task message, a peer message, a
-- report (attempt id) or a reference (the referencing task id; source is the
-- report's use). It ends with its context or at ends_at. path is the read-only
-- file its recipients share (NULL for a file lost before the import).
CREATE TABLE file_uses (
  sequence INTEGER PRIMARY KEY AUTOINCREMENT,
  id TEXT NOT NULL UNIQUE CHECK(length(id)=27 AND substr(id,1,3)='fu_'),
  sha256 TEXT NOT NULL CHECK(length(sha256)=64),
  size INTEGER NOT NULL CHECK(size BETWEEN 0 AND 8388608),
  name TEXT NOT NULL CHECK(length(CAST(name AS BLOB)) BETWEEN 1 AND 128),
  media TEXT NOT NULL CHECK(length(media) BETWEEN 1 AND 128),
  owner_kind TEXT NOT NULL CHECK(owner_kind IN ('brief','message','peer','report','reference')),
  owner_id TEXT NOT NULL CHECK(length(owner_id) BETWEEN 1 AND 256),
  ordinal INTEGER NOT NULL CHECK(ordinal>=0),
  context_id TEXT REFERENCES contexts(id),
  source TEXT REFERENCES file_uses(id),
  ends_at TEXT,
  created_at TEXT NOT NULL,
  ended_at TEXT,
  ended_why TEXT CHECK(ended_why IS NULL OR ended_why IN ('closed','expired','unknown','missing','restored')),
  path TEXT CHECK(path IS NULL OR substr(path,1,1)='/'),
  unknown_at TEXT,
  UNIQUE(owner_kind, owner_id, ordinal),
  CHECK((ended_at IS NULL) = (ended_why IS NULL)),
  CHECK((context_id IS NULL) = (ends_at IS NOT NULL)),
  CHECK((owner_kind='reference') = (source IS NOT NULL))
);
CREATE INDEX file_uses_owner ON file_uses(owner_kind, owner_id, ordinal);
CREATE INDEX file_uses_context ON file_uses(context_id) WHERE ended_at IS NULL;
CREATE INDEX file_uses_ends ON file_uses(ends_at) WHERE ended_at IS NULL;
CREATE INDEX file_uses_unknown ON file_uses(unknown_at) WHERE ended_at IS NULL AND unknown_at IS NOT NULL;
CREATE TRIGGER task_version AFTER UPDATE ON tasks WHEN NEW.version=OLD.version
BEGIN UPDATE tasks SET version=OLD.version+1 WHERE id=NEW.id; END;
CREATE TRIGGER task_version_attempt_insert AFTER INSERT ON attempts
BEGIN UPDATE tasks SET version=version+1 WHERE id=NEW.task_id; END;
CREATE TRIGGER task_version_attempt_update AFTER UPDATE ON attempts
BEGIN UPDATE tasks SET version=version+1 WHERE id=NEW.task_id; END;
CREATE TRIGGER task_version_result_insert AFTER INSERT ON results
BEGIN UPDATE tasks SET version=version+1 WHERE id=NEW.task_id; END;
CREATE TRIGGER task_version_result_update AFTER UPDATE ON results
BEGIN UPDATE tasks SET version=version+1 WHERE id=NEW.task_id; END;
CREATE TRIGGER link_export AFTER INSERT ON notices WHEN substr(NEW.originator,1,5)='link:'
BEGIN
  INSERT INTO link_exports(grant_id,epoch,sequence,notice_id)
  SELECT substr(NEW.originator,6),f.history_epoch,
    COALESCE((SELECT max(sequence) FROM link_exports WHERE grant_id=substr(NEW.originator,6) AND epoch=f.history_epoch),0)+1,NEW.id
  FROM federation f WHERE f.id=1;
END;
CREATE TRIGGER link_message_state AFTER UPDATE OF state,mode,control,delivery_note ON peer_messages
WHEN NEW.remote='from' AND (NEW.state IS NOT OLD.state OR NEW.mode IS NOT OLD.mode OR NEW.control IS NOT OLD.control
  OR NEW.delivery_note IS NOT OLD.delivery_note)
BEGIN
  INSERT INTO notices(id,originator,kind,fact,message_id,detail,created_at)
  VALUES('ntc_'||lower(hex(randomblob(16))),NEW.sender,'state',
    'state:'||NEW.id||':'||(SELECT count(*)+1 FROM notices WHERE message_id=NEW.id AND kind='state'),NEW.id,
    json_object('state',NEW.state,'mode',NEW.mode,'control',NEW.control,'note',COALESCE(NEW.delivery_note,'')),
    strftime('%Y-%m-%dT%H:%M:%f000000Z','now'));
END;
CREATE TRIGGER sessions_harness_seen_forward BEFORE UPDATE OF harness_seen ON sessions
WHEN OLD.harness_seen IS NOT NULL AND (NEW.harness_seen IS NULL
  OR (OLD.harness_seen='created' AND NEW.harness_seen<>'created') OR (OLD.harness_seen='none' AND NEW.harness_seen=''))
BEGIN SELECT RAISE(ABORT, 'harness_seen moves only forward'); END;
CREATE TRIGGER swarm_members_fixed BEFORE UPDATE ON swarm_members
BEGIN SELECT RAISE(ABORT, 'swarm membership is immutable'); END;
CREATE TRIGGER swarm_members_kept BEFORE DELETE ON swarm_members
BEGIN SELECT RAISE(ABORT, 'swarm membership is immutable'); END;
CREATE TRIGGER swarm_publications_fixed BEFORE UPDATE OF parent_task,context_id,attempt_id,outcome,detail,created_at ON swarm_publications
BEGIN SELECT RAISE(ABORT, 'a swarm publication is immutable'); END;
CREATE TRIGGER swarm_publications_accepted BEFORE UPDATE OF accepted_at ON swarm_publications WHEN OLD.accepted_at IS NOT NULL
BEGIN SELECT RAISE(ABORT, 'a swarm publication is accepted once'); END;
CREATE TRIGGER swarm_publications_kept BEFORE DELETE ON swarm_publications
BEGIN SELECT RAISE(ABORT, 'a swarm publication is immutable'); END;
INSERT INTO settings(id,revision,body) VALUES(1,0,'{}');
INSERT INTO federation(id,machine_id,history_epoch)
VALUES(1,'mch_'||lower(hex(randomblob(16))),'hep_'||lower(hex(randomblob(16))));
INSERT INTO usage_capture(id,since) VALUES(1,strftime('%Y-%m-%dT%H:%M:%f','now')||'000000Z');
`
