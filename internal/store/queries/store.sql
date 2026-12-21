-- name: UpsertServer :one
INSERT INTO servers (name, command, first_seen, last_seen)
VALUES (?, ?, ?, ?)
ON CONFLICT (name) DO UPDATE SET
    command = excluded.command,
    last_seen = excluded.last_seen
RETURNING id;

-- name: InsertSession :exec
INSERT INTO sessions (id, server_id, command, started_at)
VALUES (?, ?, ?, ?);

-- name: EndSession :exec
UPDATE sessions SET ended_at = ? WHERE id = ?;

-- name: InsertEvent :one
INSERT INTO events (
    session_id, time, direction, kind, method, rpc_id,
    latency_ms, size_bytes, payload, error,
    provider, model, status_code, usage_json
) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?) RETURNING id;

-- name: ListEvents :many
SELECT
    e.id, e.session_id, e.time, e.direction, e.kind, e.method, e.rpc_id,
    e.latency_ms, e.size_bytes, e.payload, e.error, e.provider, e.model,
    e.status_code, e.usage_json, s.name AS server_name
FROM events e
JOIN sessions sess ON sess.id = e.session_id
JOIN servers s ON s.id = sess.server_id
WHERE e.id > ?
  AND (CAST(? AS TEXT) = '' OR s.name = CAST(? AS TEXT))
  AND (CAST(? AS TEXT) = '' OR e.method = CAST(? AS TEXT))
  AND (CAST(? AS TEXT) = '' OR e.time >= CAST(? AS TEXT))
ORDER BY e.id DESC
LIMIT ?;

-- name: ListEventsAfter :many
SELECT
    e.id, e.session_id, e.time, e.direction, e.kind, e.method, e.rpc_id,
    e.latency_ms, e.size_bytes, e.payload, e.error, e.provider, e.model,
    e.status_code, e.usage_json, s.name AS server_name
FROM events e
JOIN sessions sess ON sess.id = e.session_id
JOIN servers s ON s.id = sess.server_id
WHERE e.id > ?
  AND (CAST(? AS TEXT) = '' OR s.name = CAST(? AS TEXT))
  AND (CAST(? AS TEXT) = '' OR e.method = CAST(? AS TEXT))
  AND (CAST(? AS TEXT) = '' OR e.time >= CAST(? AS TEXT))
ORDER BY e.id ASC
LIMIT ?;

-- name: GetEvent :one
SELECT
    e.id, e.session_id, e.time, e.direction, e.kind, e.method, e.rpc_id,
    e.latency_ms, e.size_bytes, e.payload, e.error, e.provider, e.model,
    e.status_code, e.usage_json, s.name AS server_name
FROM events e
JOIN sessions sess ON sess.id = e.session_id
JOIN servers s ON s.id = sess.server_id
WHERE e.id = ?;

-- name: MaxEventID :one
SELECT COALESCE(MAX(id), 0) FROM events;

-- name: ListSessions :many
SELECT
    sess.id, s.name AS server_name, sess.command, sess.started_at,
    sess.ended_at, COUNT(e.id) AS event_count
FROM sessions sess
JOIN servers s ON s.id = sess.server_id
LEFT JOIN events e ON e.session_id = sess.id
GROUP BY sess.id
ORDER BY sess.started_at DESC
LIMIT ?;

-- name: StatsByMethod :many
SELECT
    method,
    COUNT(*) AS calls,
    SUM(CASE WHEN error IS NOT NULL THEN 1 ELSE 0 END) AS errors
FROM events
WHERE kind = 'request'
  AND (CAST(? AS TEXT) = '' OR time >= CAST(? AS TEXT))
GROUP BY method
ORDER BY calls DESC;

-- name: LatenciesSince :many
SELECT latency_ms FROM events
WHERE latency_ms IS NOT NULL
  AND (CAST(? AS TEXT) = '' OR time >= CAST(? AS TEXT))
ORDER BY latency_ms ASC;

-- name: PurgeEventsBefore :execrows
DELETE FROM events WHERE time < ?;

-- name: PurgeSessionsBefore :execrows
DELETE FROM sessions
WHERE started_at < ?
  AND id NOT IN (SELECT DISTINCT session_id FROM events);

-- name: ListEventsPage :many
SELECT
    e.id, e.session_id, e.time, e.direction, e.kind, e.method, e.rpc_id,
    e.latency_ms, e.size_bytes, e.payload, e.error, e.provider, e.model,
    e.status_code, e.usage_json, s.name AS server_name
FROM events e
JOIN sessions sess ON sess.id = e.session_id
JOIN servers s ON s.id = sess.server_id
WHERE (CAST(? AS INTEGER) = 0 OR e.id < CAST(? AS INTEGER))
  AND (CAST(? AS TEXT) = '' OR s.name = CAST(? AS TEXT))
  AND (CAST(? AS TEXT) = '' OR e.method = CAST(? AS TEXT))
  AND (CAST(? AS TEXT) = '' OR e.session_id = CAST(? AS TEXT))
  AND (CAST(? AS TEXT) = '' OR e.payload LIKE '%' || CAST(? AS TEXT) || '%'
       OR e.method LIKE '%' || CAST(? AS TEXT) || '%')
  AND (CAST(? AS INTEGER) = 0 OR e.kind != 'unknown')
  AND (CAST(? AS INTEGER) = 0 OR sess.ended_at IS NOT NULL)
ORDER BY e.id DESC
LIMIT ?;

-- name: GetSession :one
SELECT
    sess.id, s.name AS server_name, sess.command, sess.started_at,
    sess.ended_at, COUNT(e.id) AS event_count
FROM sessions sess
JOIN servers s ON s.id = sess.server_id
LEFT JOIN events e ON e.session_id = sess.id
WHERE sess.id = ?
GROUP BY sess.id;

-- name: ListServers :many
SELECT name FROM servers ORDER BY name;

-- name: UsageEvents :many
SELECT e.time, e.session_id, e.provider, e.model, e.usage_json, s.name AS server_name
FROM events e
JOIN sessions ses ON ses.id = e.session_id
JOIN servers s ON s.id = ses.server_id
WHERE e.usage_json IS NOT NULL AND e.time >= ?
ORDER BY e.time;

-- name: LatestToolsList :many
SELECT s.name AS server_name, e.size_bytes, e.time, e.payload
FROM events e
JOIN sessions ses ON ses.id = e.session_id
JOIN servers s ON s.id = ses.server_id
WHERE e.method = 'tools/list' AND e.direction = 's2c'
  AND e.id = (SELECT MAX(e2.id) FROM events e2
              JOIN sessions ses2 ON ses2.id = e2.session_id
              WHERE ses2.server_id = ses.server_id
                AND e2.method = 'tools/list' AND e2.direction = 's2c')
ORDER BY e.size_bytes DESC;

-- name: LargestToolResults :many
SELECT e.id, e.time, s.name AS server_name, e.size_bytes
FROM events e
JOIN sessions ses ON ses.id = e.session_id
JOIN servers s ON s.id = ses.server_id
WHERE e.method = 'tools/call' AND e.direction = 's2c' AND e.time >= ?
ORDER BY e.size_bytes DESC
LIMIT ?;

-- name: InsertFinding :exec
INSERT INTO findings (event_id, time, rule_id, severity, preview)
VALUES (?, ?, ?, ?, ?);

-- name: ListFindings :many
SELECT f.id, f.event_id, f.time, f.rule_id, f.severity, f.preview,
       s.name AS server_name, e.method, e.direction
FROM findings f
JOIN events e ON e.id = f.event_id
JOIN sessions ses ON ses.id = e.session_id
JOIN servers s ON s.id = ses.server_id
ORDER BY f.id DESC
LIMIT ?;

-- name: ToolCalls :many
SELECT e.time, s.name AS server_name, e.payload
FROM events e
JOIN sessions ses ON ses.id = e.session_id
JOIN servers s ON s.id = ses.server_id
WHERE e.method = 'tools/call' AND e.direction = 'c2s' AND e.time >= ?
ORDER BY e.id;

-- name: LatestToolsListForServer :one
SELECT e.payload FROM events e
JOIN sessions ses ON ses.id = e.session_id
JOIN servers s ON s.id = ses.server_id
WHERE s.name = ? AND e.method = 'tools/list' AND e.direction = 's2c'
ORDER BY e.id DESC LIMIT 1;

-- name: ListMethods :many
SELECT DISTINCT method FROM events WHERE method != '' ORDER BY method;

-- name: DeleteSession :execrows
DELETE FROM sessions WHERE id = ?;

-- name: DeleteSessionsByServer :execrows
DELETE FROM sessions WHERE server_id IN (SELECT id FROM servers WHERE name = ?);

-- name: DeleteAllSessions :execrows
DELETE FROM sessions;

-- name: CountEvents :one
SELECT COUNT(*) FROM events;

-- name: DeleteEventsBySession :execrows
DELETE FROM events WHERE session_id = ?;

-- name: DeleteEventsByServer :execrows
DELETE FROM events WHERE session_id IN (
  SELECT sess.id FROM sessions sess JOIN servers s ON s.id = sess.server_id WHERE s.name = ?);

-- name: DeleteAllEvents :execrows
DELETE FROM events;
