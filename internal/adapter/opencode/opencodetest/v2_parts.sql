-- v2 with session_part rows (upstream opencode 2.6: content moved to
-- session_part(message_id, ordinal, type, call_id, data)). Synthetic.
INSERT INTO project VALUES ('prj2', '/home/dev/code/svc', 'git', 'svc', NULL, NULL, NULL, 1797590000000, 1797590000000, NULL, 0, NULL, '[]', NULL);
INSERT INTO session_v2 (id, project_id, slug, directory, title, version, time_created, time_updated) VALUES
 ('ses_p1', 'prj2', 'calm-sea', '/home/dev/code/svc', 'Add retry to client', '2.6.4', 1797590001000, 1797590005000);
INSERT INTO session_message (id, session_id, type, seq, time_created, time_updated, data) VALUES
 ('pm_u1', 'ses_p1', 'user', 1, 1797590001000, 1797590001000, '{"time":{"created":1797590001000},"text":"add retries with backoff"}'),
 ('pm_a1', 'ses_p1', 'assistant', 2, 1797590002000, 1797590004000, '{"time":{"created":1797590002000},"agent":"build","model":{"id":"claude-sonnet","providerID":"anthropic"},"content":[]}');
INSERT INTO session_part (message_id, session_id, ordinal, type, call_id, time_created, time_updated, data) VALUES
 ('pm_a1', 'ses_p1', 0, 'text', NULL, 1797590002000, 1797590002000, '{"type":"text","text":"I will wrap the call in a retry loop."}'),
 ('pm_a1', 'ses_p1', 1, 'tool', 'call_p1', 1797590003000, 1797590004000, '{"type":"tool","id":"call_p1","name":"edit","state":{"status":"completed","input":{"filePath":"client.go"},"output":"applied 1 edit"}}'),
 ('pm_a1', 'ses_p1', 2, 'reasoning', NULL, 1797590003500, 1797590003500, '{"type":"reasoning","text":"Exponential backoff capped at 30s."}');
