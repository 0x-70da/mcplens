package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"time"

	"github.com/0x-70da/mcplens/internal/capture"
	"github.com/0x-70da/mcplens/internal/jsonrpc"
	"github.com/0x-70da/mcplens/internal/store/sqlcgen"
)

// EventFilter narrows event listings. Empty fields match everything.
type EventFilter struct {
	Server  string
	Method  string
	Since   time.Time // zero = no lower bound
	AfterID int64
	Limit   int
}

func (f EventFilter) sinceString() string {
	if f.Since.IsZero() {
		return ""
	}
	return formatTime(f.Since)
}

func (f EventFilter) limit() int64 {
	if f.Limit <= 0 {
		return 50
	}
	return int64(f.Limit)
}

// StoredEvent is a captured event read back from the database, with its
// database id and server name.
type StoredEvent struct {
	capture.Event
	ServerName string
}

func rowToEvent(id int64, sessionID, ts, direction, kind, method string,
	rpcID sql.NullString, latency sql.NullFloat64, size int64,
	payload string, errText, provider, model sql.NullString,
	statusCode sql.NullInt64, usage sql.NullString, serverName string,
) StoredEvent {
	parsed, _ := time.Parse(timeFormat, ts)
	ev := StoredEvent{ServerName: serverName}
	ev.ID = id
	ev.SessionID = sessionID
	ev.Time = parsed
	ev.Direction = capture.Direction(direction)
	ev.Kind = jsonrpc.Kind(kind)
	ev.Method = method
	ev.ServerName = serverName
	ev.SizeBytes = int(size)
	ev.Payload = json.RawMessage(payload)
	if rpcID.Valid {
		ev.RPCID = json.RawMessage(rpcID.String)
	}
	if latency.Valid {
		ev.LatencyMs = &latency.Float64
	}
	if errText.Valid {
		ev.Error = json.RawMessage(errText.String)
	}
	ev.Provider = provider.String
	ev.Model = model.String
	ev.StatusCode = int(statusCode.Int64)
	if usage.Valid {
		ev.Usage = json.RawMessage(usage.String)
	}
	return ev
}

// ListEvents returns the most recent matching events, newest first.
func (s *Store) ListEvents(ctx context.Context, f EventFilter) ([]StoredEvent, error) {
	rows, err := s.queries.ListEvents(ctx, sqlcgen.ListEventsParams{
		// Positional placeholders: server, method and since each appear
		// twice (empty-check plus comparison).
		ID: f.AfterID, Column2: f.Server, Column3: f.Server,
		Column4: f.Method, Column5: f.Method,
		Column6: f.sinceString(), Column7: f.sinceString(), Limit: f.limit(),
	})
	if err != nil {
		return nil, fmt.Errorf("list events: %w", err)
	}
	events := make([]StoredEvent, 0, len(rows))
	for _, r := range rows {
		events = append(events, rowToEvent(r.ID, r.SessionID, r.Time, r.Direction,
			r.Kind, r.Method, r.RpcID, r.LatencyMs, r.SizeBytes, r.Payload, r.Error,
			r.Provider, r.Model, r.StatusCode, r.UsageJson, r.ServerName))
	}
	return events, nil
}

// ListEventsAfter returns matching events with id greater than the filter's
// AfterID, oldest first. It backs `logs --follow` polling.
func (s *Store) ListEventsAfter(ctx context.Context, f EventFilter) ([]StoredEvent, error) {
	rows, err := s.queries.ListEventsAfter(ctx, sqlcgen.ListEventsAfterParams{
		// Positional placeholders: server, method and since each appear
		// twice (empty-check plus comparison).
		ID: f.AfterID, Column2: f.Server, Column3: f.Server,
		Column4: f.Method, Column5: f.Method,
		Column6: f.sinceString(), Column7: f.sinceString(), Limit: f.limit(),
	})
	if err != nil {
		return nil, fmt.Errorf("list events: %w", err)
	}
	events := make([]StoredEvent, 0, len(rows))
	for _, r := range rows {
		events = append(events, rowToEvent(r.ID, r.SessionID, r.Time, r.Direction,
			r.Kind, r.Method, r.RpcID, r.LatencyMs, r.SizeBytes, r.Payload, r.Error,
			r.Provider, r.Model, r.StatusCode, r.UsageJson, r.ServerName))
	}
	return events, nil
}

// GetEvent returns one event by database id.
func (s *Store) GetEvent(ctx context.Context, id int64) (StoredEvent, error) {
	r, err := s.queries.GetEvent(ctx, id)
	if errors.Is(err, sql.ErrNoRows) {
		return StoredEvent{}, fmt.Errorf("event %d not found", id)
	}
	if err != nil {
		return StoredEvent{}, fmt.Errorf("get event: %w", err)
	}
	return rowToEvent(r.ID, r.SessionID, r.Time, r.Direction, r.Kind, r.Method,
		r.RpcID, r.LatencyMs, r.SizeBytes, r.Payload, r.Error,
		r.Provider, r.Model, r.StatusCode, r.UsageJson, r.ServerName), nil
}

// MaxEventID returns the largest event id, or 0 when empty.
func (s *Store) MaxEventID(ctx context.Context) (int64, error) {
	v, err := s.queries.MaxEventID(ctx)
	if err != nil {
		return 0, fmt.Errorf("max event id: %w", err)
	}
	switch n := v.(type) {
	case int64:
		return n, nil
	case float64:
		return int64(n), nil
	default:
		return 0, nil
	}
}

// Session is one wrapped run.
type Session struct {
	ID         string
	ServerName string
	Command    string
	StartedAt  time.Time
	EndedAt    *time.Time
	EventCount int64
}

// ListSessions returns recent sessions, newest first.
func (s *Store) ListSessions(ctx context.Context, limit int) ([]Session, error) {
	if limit <= 0 {
		limit = 20
	}
	rows, err := s.queries.ListSessions(ctx, int64(limit))
	if err != nil {
		return nil, fmt.Errorf("list sessions: %w", err)
	}
	sessions := make([]Session, 0, len(rows))
	for _, r := range rows {
		started, _ := time.Parse(timeFormat, r.StartedAt)
		sess := Session{
			ID: r.ID, ServerName: r.ServerName, Command: r.Command,
			StartedAt: started, EventCount: r.EventCount,
		}
		if r.EndedAt.Valid {
			ended, _ := time.Parse(timeFormat, r.EndedAt.String)
			sess.EndedAt = &ended
		}
		sessions = append(sessions, sess)
	}
	return sessions, nil
}

// MethodStats aggregates calls for one method.
type MethodStats struct {
	Method string
	Calls  int64
	Errors int64
}

// Stats aggregates request counts, errors and response latencies since a
// point in time (zero = all time).
type Stats struct {
	ByMethod   []MethodStats
	TotalCalls int64
	Errors     int64
	P50Ms      float64
	P95Ms      float64
	Samples    int
}

// Stats computes aggregates since the given time.
func (s *Store) Stats(ctx context.Context, since time.Time) (Stats, error) {
	sinceStr := ""
	if !since.IsZero() {
		sinceStr = formatTime(since)
	}
	rows, err := s.queries.StatsByMethod(ctx, sqlcgen.StatsByMethodParams{Column1: sinceStr, Column2: sinceStr})
	if err != nil {
		return Stats{}, fmt.Errorf("stats: %w", err)
	}
	var stats Stats
	for _, r := range rows {
		errorsCount := int64(r.Errors.Float64)
		stats.ByMethod = append(stats.ByMethod, MethodStats{
			Method: r.Method, Calls: r.Calls, Errors: errorsCount,
		})
		stats.TotalCalls += r.Calls
		stats.Errors += errorsCount
	}
	latencies, err := s.queries.LatenciesSince(ctx, sqlcgen.LatenciesSinceParams{Column1: sinceStr, Column2: sinceStr})
	if err != nil {
		return Stats{}, fmt.Errorf("stats latencies: %w", err)
	}
	values := make([]float64, 0, len(latencies))
	for _, l := range latencies {
		if l.Valid {
			values = append(values, l.Float64)
		}
	}
	sort.Float64s(values)
	stats.Samples = len(values)
	stats.P50Ms = percentile(values, 0.50)
	stats.P95Ms = percentile(values, 0.95)
	return stats, nil
}

func percentile(sorted []float64, q float64) float64 {
	if len(sorted) == 0 {
		return 0
	}
	idx := int(q * float64(len(sorted)-1))
	return sorted[idx]
}

// Purge deletes events older than before, then sessions left empty.
// It returns the numbers deleted.
func (s *Store) Purge(ctx context.Context, before time.Time) (events, sessions int64, err error) {
	err = s.withRetry(ctx, func(q *sqlcgen.Queries) error {
		var qerr error
		events, qerr = q.PurgeEventsBefore(ctx, formatTime(before))
		if qerr != nil {
			return qerr
		}
		sessions, qerr = q.PurgeSessionsBefore(ctx, formatTime(before))
		return qerr
	})
	if err != nil {
		return 0, 0, fmt.Errorf("purge: %w", err)
	}
	return events, sessions, nil
}

// PageFilter extends EventFilter for dashboard/TUI browsing: substring
// search and cursor pagination (BeforeID = last id of previous page).
type PageFilter struct {
	Server      string
	Method      string
	SessionID   string
	Search      string
	BeforeID    int64
	Limit       int
	HideUnknown bool
	EndedOnly   bool
}

// ListEventsPage returns one page of matching events, newest first.
func (s *Store) ListEventsPage(ctx context.Context, f PageFilter) ([]StoredEvent, error) {
	limit := f.Limit
	if limit <= 0 {
		limit = 50
	}
	rows, err := s.queries.ListEventsPage(ctx, sqlcgen.ListEventsPageParams{
		Column1: f.BeforeID, Column2: f.BeforeID,
		Column3: f.Server, Column4: f.Server,
		Column5: f.Method, Column6: f.Method,
		Column7: f.SessionID, Column8: f.SessionID,
		Column9: f.Search, Column10: f.Search, Column11: f.Search,
		Column12: boolInt(f.HideUnknown), Column13: boolInt(f.EndedOnly),
		Limit: int64(limit),
	})
	if err != nil {
		return nil, fmt.Errorf("list events page: %w", err)
	}
	events := make([]StoredEvent, 0, len(rows))
	for _, r := range rows {
		events = append(events, rowToEvent(r.ID, r.SessionID, r.Time, r.Direction,
			r.Kind, r.Method, r.RpcID, r.LatencyMs, r.SizeBytes, r.Payload, r.Error,
			r.Provider, r.Model, r.StatusCode, r.UsageJson, r.ServerName))
	}
	return events, nil
}

// GetSession returns one session by id.
func (s *Store) GetSession(ctx context.Context, id string) (Session, error) {
	r, err := s.queries.GetSession(ctx, id)
	if errors.Is(err, sql.ErrNoRows) {
		return Session{}, fmt.Errorf("session %s not found", id)
	}
	if err != nil {
		return Session{}, fmt.Errorf("get session: %w", err)
	}
	started, _ := time.Parse(timeFormat, r.StartedAt)
	sess := Session{
		ID: r.ID, ServerName: r.ServerName, Command: r.Command,
		StartedAt: started, EventCount: r.EventCount,
	}
	if r.EndedAt.Valid {
		ended, _ := time.Parse(timeFormat, r.EndedAt.String)
		sess.EndedAt = &ended
	}
	return sess, nil
}

// ListServers returns known server names, sorted.
func (s *Store) ListServers(ctx context.Context) ([]string, error) {
	names, err := s.queries.ListServers(ctx)
	if err != nil {
		return nil, fmt.Errorf("list servers: %w", err)
	}
	return names, nil
}

// UsageRow is one priced-usage event for cost reporting.
type UsageRow struct {
	Time      string
	SessionID string
	Provider  string
	Model     string
	UsageJSON string
	Server    string
}

// UsageEvents returns events carrying provider usage since cutoff.
func (s *Store) UsageEvents(ctx context.Context, since time.Time) ([]UsageRow, error) {
	rows, err := s.queries.UsageEvents(ctx, formatTime(since))
	if err != nil {
		return nil, err
	}
	out := make([]UsageRow, 0, len(rows))
	for _, r := range rows {
		out = append(out, UsageRow{
			Time: r.Time, SessionID: r.SessionID, Provider: r.Provider.String,
			Model: r.Model.String, UsageJSON: r.UsageJson.String, Server: r.ServerName,
		})
	}
	return out, nil
}

// ToolsListRow is the latest tools/list response for one server.
type ToolsListRow struct {
	Server    string
	SizeBytes int64
	Time      string
	Payload   string
}

// LatestToolsList returns latest tools/list per server.
func (s *Store) LatestToolsList(ctx context.Context) ([]ToolsListRow, error) {
	rows, err := s.queries.LatestToolsList(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]ToolsListRow, 0, len(rows))
	for _, r := range rows {
		out = append(out, ToolsListRow{r.ServerName, r.SizeBytes, r.Time, r.Payload})
	}
	return out, nil
}

// ToolResultRow is one large tools/call result.
type ToolResultRow struct {
	ID        int64
	Time      string
	Server    string
	SizeBytes int64
}

// LargestToolResults returns biggest tools/call results since cutoff.
func (s *Store) LargestToolResults(ctx context.Context, since time.Time, limit int) ([]ToolResultRow, error) {
	rows, err := s.queries.LargestToolResults(ctx, sqlcgen.LargestToolResultsParams{
		Time: formatTime(since), Limit: int64(limit),
	})
	if err != nil {
		return nil, err
	}
	out := make([]ToolResultRow, 0, len(rows))
	for _, r := range rows {
		out = append(out, ToolResultRow{r.ID, r.Time, r.ServerName, r.SizeBytes})
	}
	return out, nil
}

// FindingRow is one secret/PII finding.
type FindingRow struct {
	ID        int64
	EventID   int64
	Time      string
	RuleID    string
	Severity  string
	Preview   string
	Server    string
	Method    string
	Direction string
}

// ListFindings returns recent findings, newest first.
func (s *Store) ListFindings(ctx context.Context, limit int) ([]FindingRow, error) {
	rows, err := s.queries.ListFindings(ctx, int64(limit))
	if err != nil {
		return nil, err
	}
	out := make([]FindingRow, 0, len(rows))
	for _, r := range rows {
		out = append(out, FindingRow{
			ID: r.ID, EventID: r.EventID, Time: r.Time, RuleID: r.RuleID,
			Severity: r.Severity, Preview: r.Preview, Server: r.ServerName,
			Method: r.Method, Direction: r.Direction,
		})
	}
	return out, nil
}

// ToolCallRow is one recorded tools/call request.
type ToolCallRow struct {
	Time    string
	Server  string
	Payload []byte
}

// ToolCalls returns recorded tools/call requests since cutoff.
func (s *Store) ToolCalls(ctx context.Context, since time.Time) ([]ToolCallRow, error) {
	rows, err := s.queries.ToolCalls(ctx, formatTime(since))
	if err != nil {
		return nil, err
	}
	out := make([]ToolCallRow, 0, len(rows))
	for _, r := range rows {
		out = append(out, ToolCallRow{r.Time, r.ServerName, []byte(r.Payload)})
	}
	return out, nil
}

func boolInt(b bool) int64 {
	if b {
		return 1
	}
	return 0
}

// ListMethods returns distinct recorded methods.
func (s *Store) ListMethods(ctx context.Context) ([]string, error) {
	return s.queries.ListMethods(ctx)
}

// DeleteSession removes one session and its events/findings.
func (s *Store) DeleteSession(ctx context.Context, id string) (events int64, err error) {
	events, err = s.queries.DeleteEventsBySession(ctx, id)
	if err != nil {
		return 0, err
	}
	_, err = s.queries.DeleteSession(ctx, id)
	return events, err
}

// DeleteByServer removes all sessions/events for one server.
func (s *Store) DeleteByServer(ctx context.Context, name string) (events, sessions int64, err error) {
	events, err = s.queries.DeleteEventsByServer(ctx, name)
	if err != nil {
		return 0, 0, err
	}
	sessions, err = s.queries.DeleteSessionsByServer(ctx, name)
	return events, sessions, err
}

// DeleteAll removes every session/event/finding.
func (s *Store) DeleteAll(ctx context.Context) (events, sessions int64, err error) {
	events, err = s.queries.DeleteAllEvents(ctx)
	if err != nil {
		return 0, 0, err
	}
	sessions, err = s.queries.DeleteAllSessions(ctx)
	return events, sessions, err
}
