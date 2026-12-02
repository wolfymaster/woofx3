-- Rows as the oldest supported release (v0.78.0) stores them: event names in
-- the spelling used before the naming grammar, in every store the stored-name
-- migration rewrites. Run against a database that release has migrated.
INSERT INTO triggers (id, name, event, manifest_id) VALUES
  ('00000000-0000-0000-0000-0000000000a1', 'follow', 'channel.follow', 'follow'),
  ('00000000-0000-0000-0000-0000000000a2', 'chat line', 'user.message', 'chat-line'),
  ('00000000-0000-0000-0000-0000000000a3', 'slug command', 'chat.command.1up', 'slug-command'),
  ('00000000-0000-0000-0000-0000000000a4', 'stream start', 'stream.online', 'stream-start');

INSERT INTO workflow_definitions (id, name, trigger, steps) VALUES (
  '00000000-0000-0000-0000-0000000000b1',
  'follow thanks',
  '{"type":"event","event":"channel.follow"}'::jsonb,
  '[{"id":"say","type":"action","action":"chat.reply","parameters":{"message":"thanks for the channel.follow"}},{"id":"hold","type":"wait","wait":{"type":"event","event":"user.message","timeout":"5m"}}]'::jsonb
);

INSERT INTO commands (id, command, actions) VALUES (
  '00000000-0000-0000-0000-0000000000c1',
  'hold',
  '[{"id":"hold","type":"wait","wait":{"type":"event","event":"channel.follow","timeout":"5m"}}]'::jsonb
);

INSERT INTO settings (key, value) VALUES
  ('eventLog.selection', '{"shown":["channel.follow","acme.thing.happened"],"hidden":["channel.raid"]}');

INSERT INTO stream_sessions (id, status, started_at, ended_at)
  VALUES ('00000000-0000-0000-0000-0000000000d1', 'closed', '2026-11-01 12:00:00+00', '2026-11-01 13:00:00+00');
INSERT INTO stream_session_compactions (session_id, window_started_at, window_ended_at, compacted_at)
  VALUES ('00000000-0000-0000-0000-0000000000d1', '2026-11-01 12:00:00+00', '2026-11-01 13:00:00+00', '2026-11-01 14:00:00+00');
INSERT INTO session_timeline_events (session_id, user_event_id, event_id, source, event_type, platform, occurred_at, recorded_at) VALUES
  ('00000000-0000-0000-0000-0000000000d1', '00000000-0000-0000-0000-0000000000e1', 'e1', 'twitch', 'channel.follow', 'twitch', '2026-11-01 12:00:00+00', '2026-11-01 12:00:00+00'),
  ('00000000-0000-0000-0000-0000000000d1', '00000000-0000-0000-0000-0000000000e2', 'e2', 'twitch', 'channel.follow', 'twitch', '2026-11-01 12:00:00+00', '2026-11-01 12:00:00+00'),
  ('00000000-0000-0000-0000-0000000000d1', '00000000-0000-0000-0000-0000000000e3', 'e3', 'twitch', 'channel.follow', 'twitch', '2026-11-01 12:00:00+00', '2026-11-01 12:00:00+00');

INSERT INTO worker_events (id, event_type, entity_type, entity_id, operation, payload, status, nats_subject)
  VALUES ('00000000-0000-0000-0000-0000000000f1', 'db.workflow.created.system', 'workflow', 'w', 'created', '{}'::jsonb, 'pending', 'db.workflow.created.system');
