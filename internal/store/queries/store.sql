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

-- name: InsertEvent :exec
INSERT INTO events (
    session_id, time, direction, kind, method, rpc_id,
    latency_ms, size_bytes, payload, error,
    provider, model, status_code, usage_json
) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?);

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
