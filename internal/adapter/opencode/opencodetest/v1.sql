-- opencode v1 SQLite layout (1.2.x: session/message/part with JSON data).
-- Column set follows upstream packages/opencode/src/session/session.sql.ts;
-- needs a real-data smoke on a v1 install. Synthetic rows.
CREATE TABLE IF NOT EXISTS `project` (`id` text PRIMARY KEY, `worktree` text NOT NULL, `vcs` text, `name` text,
  `time_created` integer NOT NULL, `time_updated` integer NOT NULL, `sandboxes` text NOT NULL DEFAULT '[]');
CREATE TABLE `session` (
  `id` text PRIMARY KEY, `project_id` text NOT NULL, `parent_id` text, `slug` text NOT NULL, `directory` text NOT NULL,
  `title` text NOT NULL, `version` text NOT NULL, `share_url` text, `summary_additions` integer,
  `summary_deletions` integer, `summary_files` integer, `summary_diffs` text, `revert` text, `permission` text,
  `time_created` integer NOT NULL, `time_updated` integer NOT NULL, `time_compacting` integer, `time_archived` integer
);
CREATE TABLE `message` (
  `id` text PRIMARY KEY, `session_id` text NOT NULL, `time_created` integer NOT NULL, `time_updated` integer NOT NULL,
  `data` text NOT NULL
);
CREATE TABLE `part` (
  `id` text PRIMARY KEY, `message_id` text NOT NULL, `session_id` text NOT NULL, `time_created` integer NOT NULL,
  `time_updated` integer NOT NULL, `data` text NOT NULL
);
INSERT INTO project (id, worktree, vcs, name, time_created, time_updated, sandboxes) VALUES ('prj0', '/home/dev/code/old', 'git', 'old', 1790000000000, 1790000000000, '[]');
INSERT INTO session VALUES
 ('ses_v1a', 'prj0', NULL, 'old-oak', '/home/dev/code/old', 'Migrate config loader', '1.2.3', NULL, NULL, NULL, NULL, NULL, NULL, NULL, 1790000001000, 1790000009000, NULL, NULL),
 ('ses_v1b', 'prj0', 'ses_v1a', 'young-oak', '/home/dev/code/old', 'Subagent: scan files', '1.2.3', NULL, NULL, NULL, NULL, NULL, NULL, NULL, 1790000002000, 1790000003000, NULL, NULL);
INSERT INTO message VALUES
 ('msg_01', 'ses_v1a', 1790000001000, 1790000001000, '{"id":"msg_01","sessionID":"ses_v1a","role":"user","time":{"created":1790000001000}}'),
 ('msg_02', 'ses_v1a', 1790000002000, 1790000008000, '{"id":"msg_02","sessionID":"ses_v1a","role":"assistant","modelID":"claude-sonnet","providerID":"anthropic","time":{"created":1790000002000,"completed":1790000008000}}'),
 ('msg_03', 'ses_v1a', 1790000008500, 1790000008500, '{"id":"msg_03","sessionID":"ses_v1a","role":"assistant","summary":true,"time":{"created":1790000008500}}'),
 ('msg_b1', 'ses_v1b', 1790000002000, 1790000002000, '{"id":"msg_b1","sessionID":"ses_v1b","role":"user","time":{"created":1790000002000}}');
INSERT INTO part VALUES
 ('prt_01', 'msg_01', 'ses_v1a', 1790000001000, 1790000001000, '{"type":"text","text":"move the config loader to TOML"}'),
 ('prt_02', 'msg_02', 'ses_v1a', 1790000002000, 1790000002000, '{"type":"step-start"}'),
 ('prt_03', 'msg_02', 'ses_v1a', 1790000002100, 1790000002100, '{"type":"reasoning","text":"Check the current loader."}'),
 ('prt_04', 'msg_02', 'ses_v1a', 1790000003000, 1790000004000, '{"type":"tool","callID":"toolu_1","tool":"grep","state":{"status":"completed","input":{"pattern":"LoadConfig"},"output":"config.go:12: func LoadConfig","title":"LoadConfig","metadata":{},"time":{"start":1790000003000,"end":1790000004000}}}'),
 ('prt_05', 'msg_02', 'ses_v1a', 1790000005000, 1790000005000, '{"type":"patch","hash":"abc","files":["config.go"]}'),
 ('prt_06', 'msg_02', 'ses_v1a', 1790000006000, 1790000006000, '{"type":"text","text":"Switched the loader to BurntSushi/toml."}'),
 ('prt_07', 'msg_02', 'ses_v1a', 1790000007000, 1790000007000, '{"type":"step-finish","reason":"stop"}'),
 ('prt_08', 'msg_03', 'ses_v1a', 1790000008500, 1790000008500, '{"type":"compaction","auto":true}'),
 ('prt_09', 'msg_03', 'ses_v1a', 1790000008600, 1790000008600, '{"type":"text","text":"Summary: loader now reads TOML."}'),
 ('prt_b1', 'msg_b1', 'ses_v1b', 1790000002000, 1790000002000, '{"type":"text","text":"list files under config/"}');
-- Session metadata (v1 has no tokens, cost or agent).
UPDATE session SET summary_additions = 7, summary_deletions = 1, summary_files = 1,
    share_url = 'https://share.invalid/SECRET-SHARE-TOKEN', time_archived = 1790000010000
  WHERE id = 'ses_v1a';
