-- v2 with inline session_message.data.content (opencode 2.2/2.3). Synthetic.
INSERT INTO project VALUES ('prj1', '/home/dev/code/app', 'git', 'app', NULL, NULL, NULL, 1797580000000, 1797580000000, NULL, 0, NULL, '[]', NULL);
INSERT INTO session_v2 (id, project_id, parent_id, fork_session_id, slug, directory, title, version, model, time_created, time_updated) VALUES
 ('ses_v2a', 'prj1', NULL, NULL, 'quiet-river', '/home/dev/code/app', 'Fix flaky parser test', '2.3.0', '{"id":"deepseek-flash","providerID":"deepseek","variant":"none"}', 1797580001000, 1797580009000),
 ('ses_v2child', 'prj1', 'ses_v2a', NULL, 'small-stone', '/home/dev/code/app', 'Explore subagent', '2.3.0', NULL, 1797580003000, 1797580004000),
 ('ses_v2fork', 'prj1', NULL, 'ses_v2a', 'bright-leaf', '/home/dev/code/app', 'Forked attempt', '2.3.0', NULL, 1797580010000, 1797580011000);
INSERT INTO session_message (id, session_id, type, seq, time_created, time_updated, data) VALUES
 ('msg_u1', 'ses_v2a', 'user', 1, 1797580001000, 1797580001000, '{"time":{"created":1797580001000},"text":"the parser test is flaky, fix it","files":[],"agents":[]}'),
 ('msg_a1', 'ses_v2a', 'assistant', 2, 1797580002000, 1797580005000, '{"time":{"created":1797580002000,"completed":1797580005000},"agent":"build","model":{"id":"deepseek-flash","providerID":"deepseek","variant":"none"},"content":[{"type":"reasoning","text":"Look at the test first."},{"type":"tool","id":"call_1","name":"bash","executed":true,"state":{"status":"completed","input":{"command":"go test ./parser"},"content":[{"type":"text","text":"FAIL parser_test.go:42"}],"metadata":{"truncated":false}},"time":{"created":1797580002000,"completed":1797580003000}},{"type":"tool","id":"call_2","name":"read","executed":true,"state":{"status":"error","input":{"filePath":"missing.go"},"error":{"type":"NotFound","message":"file not found"}}},{"type":"text","text":"The test races on a shared map."}],"finish":"stop"}'),
 ('msg_i1', 'ses_v2a', 'idle', 3, 1797580006000, 1797580006000, '{"time":{"created":1797580006000},"outcome":"done"}'),
 ('msg_s1', 'ses_v2a', 'synthetic', 4, 1797580007000, 1797580007000, '{"time":{"created":1797580007000},"text":"Session resumed","description":"resume"}'),
 ('msg_c1', 'ses_v2a', 'compaction', 5, 1797580008000, 1797580008000, '{"time":{"created":1797580008000},"text":"Summary: fixed the parser race."}'),
 ('msg_m1', 'ses_v2a', 'model-switched', 6, 1797580008500, 1797580008500, '{"time":{"created":1797580008500},"model":{"id":"x"},"previous":{"id":"y"}}'),
 ('msg_cu1', 'ses_v2child', 'user', 1, 1797580003000, 1797580003000, '{"time":{"created":1797580003000},"text":"find uses of parseLine","files":[],"agents":[]}'),
 ('msg_fu1', 'ses_v2fork', 'user', 1, 1797580010000, 1797580010000, '{"time":{"created":1797580010000},"text":"try a mutex instead","files":[],"agents":[]}');
-- Session metadata: ses_v2a has every mapped column (and a share URL,
-- which is a bearer link and must not be stored); ses_v2fork is archived.
UPDATE session_v2 SET agent = 'build', cost = 0.0421, tokens_input = 5100, tokens_output = 830, tokens_reasoning = 120,
    tokens_cache_read = 20480, tokens_cache_write = 1024, summary_additions = 12, summary_deletions = 3, summary_files = 2,
    share_url = 'https://share.invalid/SECRET-SHARE-TOKEN', workspace_id = 'wrk_1', time_idle = 1797580008000,
    idle_outcome = 'done', revert = '{"messageID":"SECRET-REVERT"}', permission = '[]'
  WHERE id = 'ses_v2a';
UPDATE session_v2 SET time_archived = 1797580012000 WHERE id = 'ses_v2fork';
