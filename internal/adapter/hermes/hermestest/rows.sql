-- Synthetic Hermes rows for tests. No real data. Times are epoch seconds
-- around 2026-12-18. Fake credentials are concatenated so scanners skip
-- this file.
INSERT INTO schema_version (version) VALUES (35);

INSERT INTO sessions (id, source, created_source, title, started_at, ended_at, end_reason, session_key, chat_id, chat_type, thread_id, user_id, model, cwd, last_activity_at, parent_session_id, model_config) VALUES
 ('20261218_100000_disc0001', 'discord',  NULL,  'Installera atuin på Hermès med threads', 1797588000, NULL, NULL, 'agent:main:discord:thread:111:222', '111', 'thread', '222', 'u1', 'claude-opus', '/root', 1797588100, NULL, NULL),
 ('20261218_100500_tele0001', 'telegram', NULL,  'Telegram budget chat',                  1797588300, NULL, NULL, 'agent:main:telegram:dm:333', '333', 'dm', NULL, 'u1', 'claude-opus', NULL, 1797588400, NULL, NULL),
 ('20261218_101000_slac0001', 'slack',    NULL,  'Slack standup notes',                   1797588600, 1797588700, 'session_reset', NULL, NULL, NULL, NULL, NULL, NULL, NULL, NULL, NULL, NULL),
 ('20261218_101500_cli00001', 'local',    'cli', 'Local refactor',                        1797588900, 1797589000, 'cli_close', NULL, NULL, NULL, NULL, NULL, NULL, '/home/banjo/code/x', NULL, NULL, NULL),
 ('20261218_102000_cron0001', 'cron',     NULL,  'Nightly digest',                        1797589200, 1797589300, NULL, NULL, NULL, NULL, NULL, NULL, NULL, NULL, NULL, NULL, NULL),
 ('20261218_102500_subag001', 'subagent', NULL,  'Research subtask',                      1797589500, 1797589600, NULL, NULL, NULL, NULL, NULL, NULL, NULL, NULL, NULL, '20261218_100000_disc0001', '{"_delegate_from":"20261218_100000_disc0001"}'),
 ('20261218_103000_comp0001', 'discord',  NULL,  'Long thread part 1',                    1797589800, 1797589900, 'compression', 'agent:main:discord:thread:111:444', '111', 'thread', '444', NULL, NULL, NULL, NULL, NULL, NULL),
 ('20261218_103100_comp0002', 'discord',  NULL,  'Long thread part 2',                    1797589910, NULL, NULL, 'agent:main:discord:thread:111:444', '111', 'thread', '444', NULL, NULL, NULL, NULL, '20261218_103000_comp0001', NULL),
 ('20261218_103500_fork0001', 'telegram', NULL,  'Budget chat (branch)',                  1797590100, NULL, NULL, NULL, NULL, NULL, NULL, NULL, NULL, NULL, NULL, '20261218_100500_tele0001', '{"_branched_from":"20261218_100500_tele0001"}'),
 ('20261218_104000_auth0001', 'auth-check', NULL, NULL,                                    1797590400, 1797590401, NULL, NULL, NULL, NULL, NULL, NULL, NULL, NULL, NULL, NULL, NULL),
 ('20261218_104500_ones0001', 'oneshot',  NULL,  'One-shot question',                     1797590700, 1797590710, NULL, NULL, NULL, NULL, NULL, NULL, NULL, NULL, NULL, NULL, NULL),
 ('20261218_164033_fb55f6c9', 'discord',  NULL,  'Advanced delegation design',            1797611033, NULL, NULL, 'agent:main:discord:thread:111:555', '111', 'thread', '555', NULL, NULL, NULL, NULL, NULL, NULL),
 ('20261218_105000_subag002', 'subagent', NULL,  'Nested subtask',                        1797591000, 1797591100, NULL, NULL, NULL, NULL, NULL, NULL, NULL, NULL, NULL, '20261218_102500_subag001', '{"_delegate_from":"20261218_102500_subag001"}');

-- Discord thread: every visibility case.
INSERT INTO messages (session_id, message_uid, role, content, tool_call_id, tool_calls, tool_name, timestamp, active, compacted, _compressed_summary, display_kind, observed, reasoning) VALUES
 ('20261218_100000_disc0001', 'd-u1', 'user', 'Kan du installera atuin på hermes?', NULL, NULL, NULL, 1797588001, 0, 1, 0, NULL, 0, NULL),
 ('20261218_100000_disc0001', 'd-a1', 'assistant', 'Checking the host first.', NULL, '[{"id":"call_ls","type":"function","function":{"name":"terminal","arguments":"{\"command\":\"ls /usr/local/bin\"}"}}]', NULL, 1797588002, 1, 0, 0, NULL, 0, 'Need to see what is installed.'),
 ('20261218_100000_disc0001', 'd-t1', 'tool', 'atuin\nhermes', 'call_ls', NULL, 'terminal', 1797588003, 1, 0, 0, NULL, 0, NULL),
 ('20261218_100000_disc0001', 'd-x1', 'assistant', 'UNDONE reply that was rewound', NULL, NULL, NULL, 1797588004, 0, 0, 0, NULL, 0, NULL),
 ('20261218_100000_disc0001', 'd-s1', 'assistant', 'COMPRESSED summary row', NULL, NULL, NULL, 1797588005, 1, 0, 1, NULL, 0, NULL),
 ('20261218_100000_disc0001', 'd-h1', 'assistant', 'HIDDEN display row', NULL, NULL, NULL, 1797588006, 1, 0, 0, 'hidden', 0, NULL),
 ('20261218_100000_disc0001', 'd-o1', 'user', 'OBSERVED channel chatter', NULL, NULL, NULL, 1797588007, 1, 0, 0, NULL, 1, NULL),
 ('20261218_100000_disc0001', 'd-m1', 'session_meta', NULL, NULL, NULL, NULL, 1797588008, 1, 0, 0, NULL, 0, NULL),
 ('20261218_100000_disc0001', 'd-a2', 'assistant', 'Atuin is installed; threads enabled.', NULL, NULL, NULL, 1797588009, 1, 0, 0, NULL, 0, NULL);

-- Telegram: a fake GitHub token and a 100 KiB tool output.
INSERT INTO messages (session_id, message_uid, role, content, tool_call_id, tool_calls, tool_name, timestamp) VALUES
 ('20261218_100500_tele0001', 't-u1', 'user', 'my token is ' || 'gh' || 'p_' || 'aB3dE5fG7hJ9kL2mN4pQ6rS8tU0vWxYzaB3d' || ' please store it', NULL, NULL, NULL, 1797588301),
 ('20261218_100500_tele0001', 't-a1', 'assistant', 'Reading the budget file.', NULL, '[{"id":"call_cat","type":"function","function":{"name":"read_file","arguments":"{\"path\":\"budget.csv\"}"}}]', NULL, 1797588302),
 ('20261218_100500_tele0001', 't-t1', 'tool', 'HEAD' || replace(hex(zeroblob(51200)), '0', 'x') || 'TAIL', 'call_cat', NULL, 'read_file', 1797588303),
 ('20261218_100500_tele0001', 't-a2', 'assistant', 'Budget looks fine.', NULL, NULL, NULL, 1797588304);

INSERT INTO messages (session_id, message_uid, role, content, timestamp) VALUES
 ('20261218_101000_slac0001', 's-u1', 'user', 'standup: shipped the slack bridge', 1797588601),
 ('20261218_101000_slac0001', 's-a1', 'assistant', 'Noted.', 1797588602),
 ('20261218_101500_cli00001', 'c-u1', 'user', 'refactor the parser', 1797588901),
 ('20261218_101500_cli00001', 'c-a1', 'assistant', 'Done.', 1797588902),
 ('20261218_102000_cron0001', 'r-u1', 'user', 'nightly digest run', 1797589201),
 ('20261218_102500_subag001', 'sa-u1', 'user', 'research atuin threads importer', 1797589501),
 ('20261218_102500_subag001', 'sa-a1', 'assistant', 'The importer filters gateway sources.', 1797589502),
 ('20261218_105000_subag002', 'sb-u1', 'user', 'nested lookup', 1797591001),
 ('20261218_103000_comp0001', 'p-u1', 'user', 'start of a long thread', 1797589801),
 ('20261218_103100_comp0002', 'q-u1', 'user', 'continued after compression', 1797589911),
 ('20261218_103500_fork0001', 'f-u1', 'user', 'what if we cut costs instead', 1797590101),
 ('20261218_104000_auth0001', 'a-u1', 'user', 'auth probe', 1797590400.5),
 ('20261218_104500_ones0001', 'o-u1', 'user', 'what is 2+2', 1797590701),
 ('20261218_104500_ones0001', 'o-a1', 'assistant', '4', 1797590702),
 ('20261218_164033_fb55f6c9', 'ad-u1', 'user', 'design the advanced-delegation flow', 1797611034),
 ('20261218_164033_fb55f6c9', 'ad-a1', 'assistant', 'Advanced delegation hands subtasks to subagents.', 1797611035);

-- Telegram carries every metadata column histori maps, plus columns it
-- must never read (system_prompt, billing_base_url, model_config, raw
-- origin_json fields beyond the kept ones, runtime state). Slack has none.
UPDATE sessions SET git_branch = 'feat/budget', git_repo_root = '/srv/budget', billing_provider = 'openrouter',
    billing_base_url = 'https://billing.invalid/SECRET-BASE-URL', billing_mode = 'metered',
    system_prompt = 'SECRET-SYSTEM-PROMPT', system_prompt_hash = 'SECRET-PROMPT-HASH',
    model_config = '{"temperature":0.7,"key":"SECRET-MODEL-CONFIG"}',
    input_tokens = 1200, output_tokens = 340, reasoning_tokens = 56, cache_read_tokens = 7800, cache_write_tokens = 0,
    estimated_cost_usd = 0.0123, actual_cost_usd = NULL, cost_status = 'estimated', cost_source = 'pricing_table',
    tool_call_count = 3, api_call_count = 4, archived = 0, auto_archived = 1, user_id = NULL,
    origin_json = '{"platform":"telegram","chat_id":"333","chat_name":"Budget DM","chat_type":"dm","user_id":4242,"user_name":"Test User","thread_id":null,"chat_topic":"Q4 budget","guild_id":"g-old","scope_id":"scope-1","secret":"SECRET-ORIGIN-FIELD"}',
    title_source = 'auto', project_id = 'proj-7', last_read_at = 1797588999, prompt_cache_clock = 'SECRET-CACHE-CLOCK',
    transport_profile = 'SECRET-TRANSPORT', pinned = 1, hidden = 0, handoff_state = 'SECRET-HANDOFF'
  WHERE id = '20261218_100500_tele0001';
