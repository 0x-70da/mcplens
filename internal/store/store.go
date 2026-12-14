// Package store persists captured traffic in a shared SQLite database
// (WAL mode), so every wrap process writes to the same history and the
// viewer commands read it back. Storage failures never affect traffic:
// writes retry on SQLITE_BUSY, then drop and count.
package store

import (
	"context"
	"database/sql"
	"embed"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/pressly/goose/v3"
	_ "modernc.org/sqlite" // pure-Go SQLite driver, no CGO

	"github.com/0x-70da/mcplens/internal/capture"
	"github.com/0x-70da/mcplens/internal/detect"
	"github.com/0x-70da/mcplens/internal/policy"
	"github.com/0x-70da/mcplens/internal/store/sqlcgen"
)

//go:embed migrations/*.sql
var migrationsFS embed.FS

// Store is a handle to the mcplens SQLite database.
type Store struct {
	db         *sql.DB
	queries    *sqlcgen.Queries
	detectMode string
}

// SetDetectMode sets secret/PII handling: log-only (default),
// redact-in-logs, or block (redacts until MVP 7 enforcement).
func (s *Store) SetDetectMode(mode string) { s.detectMode = mode }

// Open opens (creating if needed) the database at path, applies migrations,
// and enables WAL with a busy timeout for concurrent writer processes.
func Open(ctx context.Context, path string) (*Store, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, fmt.Errorf("create data directory: %w", err)
	}
	dsn := "file:" + path + "?_pragma=journal_mode(WAL)&_pragma=busy_timeout(5000)" +
		"&_pragma=synchronous(NORMAL)&_pragma=foreign_keys(ON)"
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, fmt.Errorf("open database: %w", err)
	}
	// One connection per process serializes our own writes; WAL plus
	// busy_timeout handles other processes.
	db.SetMaxOpenConns(1)
	// Concurrent first opens can hit SQLITE_BUSY while WAL is being set
	// up; retry briefly instead of failing the wrap.
	var pingErr error
	for attempt := range 20 {
		if pingErr = db.PingContext(ctx); pingErr == nil {
			break
		}
		if !isBusy(pingErr) {
			break
		}
		select {
		case <-ctx.Done():
			_ = db.Close()
			return nil, ctx.Err()
		case <-time.After(time.Duration(attempt+1) * 25 * time.Millisecond):
		}
	}
	if pingErr != nil {
		_ = db.Close()
		return nil, fmt.Errorf("open database: %w", pingErr)
	}
	if err := migrate(ctx, db); err != nil {
		_ = db.Close()
		return nil, err
	}
	// Captured traffic is private: owner-only database file.
	if err := os.Chmod(path, 0o600); err != nil && !os.IsNotExist(err) {
		_ = db.Close()
		return nil, fmt.Errorf("restrict database permissions: %w", err)
	}
	return &Store{db: db, queries: sqlcgen.New(db)}, nil
}

// migrateMu serializes goose's package-level configuration within a
// process; cross-process first-open races retry below.
var migrateMu sync.Mutex

func migrate(ctx context.Context, db *sql.DB) error {
	sub, err := fs.Sub(migrationsFS, "migrations")
	if err != nil {
		return fmt.Errorf("load migrations: %w", err)
	}
	migrateMu.Lock()
	defer migrateMu.Unlock()
	goose.SetBaseFS(sub)
	defer goose.SetBaseFS(nil)
	if err := goose.SetDialect("sqlite3"); err != nil {
		return fmt.Errorf("set migration dialect: %w", err)
	}
	goose.SetLogger(goose.NopLogger())
	// Several wrap processes may open a fresh database at once; the loser
	// of the goose_db_version creation race retries until migrations land.
	var upErr error
	for attempt := range 20 {
		if upErr = goose.UpContext(ctx, db, "."); upErr == nil {
			return nil
		}
		if !isBusy(upErr) && !strings.Contains(upErr.Error(), "already exists") &&
			!strings.Contains(upErr.Error(), "no such table: goose_db_version") {
			break
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(time.Duration(attempt+1) * 25 * time.Millisecond):
		}
	}
	return fmt.Errorf("apply migrations: %w", upErr)
}

// Close closes the database.
func (s *Store) Close() error { return s.db.Close() }

// DB exposes the underlying handle for tests and migrations tooling.
func (s *Store) DB() *sql.DB { return s.db }

const timeFormat = time.RFC3339Nano

func formatTime(t time.Time) string { return t.UTC().Format(timeFormat) }

// StartSession upserts the server row and inserts the session row.
func (s *Store) StartSession(ctx context.Context, sessionID, serverName, command string, started time.Time) error {
	return s.withRetry(ctx, func(q *sqlcgen.Queries) error {
		serverID, err := q.UpsertServer(ctx, sqlcgen.UpsertServerParams{
			Name: serverName, Command: command,
			FirstSeen: formatTime(started), LastSeen: formatTime(started),
		})
		if err != nil {
			return err
		}
		return q.InsertSession(ctx, sqlcgen.InsertSessionParams{
			ID: sessionID, ServerID: serverID, Command: command, StartedAt: formatTime(started),
		})
	})
}

// EndSession stamps the session's end time.
func (s *Store) EndSession(ctx context.Context, sessionID string, ended time.Time) error {
	return s.withRetry(ctx, func(q *sqlcgen.Queries) error {
		return q.EndSession(ctx, sqlcgen.EndSessionParams{
			EndedAt: sql.NullString{String: formatTime(ended), Valid: true},
			ID:      sessionID,
		})
	})
}

// InsertEvents writes a batch in one transaction.
func (s *Store) InsertEvents(ctx context.Context, events []capture.Event) error {
	if len(events) == 0 {
		return nil
	}
	return s.withRetry(ctx, func(_ *sqlcgen.Queries) error {
		tx, err := s.db.BeginTx(ctx, nil)
		if err != nil {
			return err
		}
		defer func() { _ = tx.Rollback() }()
		q := s.queries.WithTx(tx)
		for _, ev := range events {
			findings := detect.Scan(ev.Payload)
			if s.detectMode == "redact-in-logs" || s.detectMode == "block" {
				ev.Payload = detect.Redact(ev.Payload, findings)
			}
			var prevToolsList string
			if ev.Method == "tools/list" && string(ev.Direction) == "s2c" {
				prevToolsList, _ = q.LatestToolsListForServer(ctx, ev.ServerName)
			}
			id, err := q.InsertEvent(ctx, eventParams(ev))
			if err != nil {
				return err
			}
			// Tool pinning: alert when tools/list changed vs previous.
			if ev.Method == "tools/list" && string(ev.Direction) == "s2c" {
				if hash, tools, ok := policy.ToolsListHash(ev.Payload); ok {
					if prevToolsList != "" {
						if prevHash, _, ok := policy.ToolsListHash([]byte(prevToolsList)); ok && prevHash != hash {
							findings = append(findings, detect.Finding{
								RuleID: "tool-definition-changed", Severity: detect.Medium,
								Preview: ev.ServerName + " tools/list changed",
							})
						}
					}
					for _, suspect := range policy.InjectionSuspects(tools) {
						findings = append(findings, detect.Finding{
							RuleID: "tool-description-injection", Severity: detect.Medium,
							Preview: ev.ServerName + "/" + suspect,
						})
					}
				}
			}
			for _, f := range findings {
				if err := q.InsertFinding(ctx, sqlcgen.InsertFindingParams{
					EventID: id, Time: formatTime(ev.Time),
					RuleID: f.RuleID, Severity: string(f.Severity), Preview: f.Preview,
				}); err != nil {
					return err
				}
			}
		}
		return tx.Commit()
	})
}

func eventParams(ev capture.Event) sqlcgen.InsertEventParams {
	params := sqlcgen.InsertEventParams{
		SessionID: ev.SessionID,
		Time:      formatTime(ev.Time),
		Direction: string(ev.Direction),
		Kind:      string(ev.Kind),
		Method:    ev.Method,
		SizeBytes: int64(ev.SizeBytes),
		Payload:   string(ev.Payload),
	}
	if ev.RPCID != nil {
		params.RpcID = sql.NullString{String: string(ev.RPCID), Valid: true}
	}
	if ev.LatencyMs != nil {
		params.LatencyMs = sql.NullFloat64{Float64: *ev.LatencyMs, Valid: true}
	}
	if ev.Error != nil {
		params.Error = sql.NullString{String: string(ev.Error), Valid: true}
	}
	if ev.Provider != "" {
		params.Provider = sql.NullString{String: ev.Provider, Valid: true}
	}
	if ev.Model != "" {
		params.Model = sql.NullString{String: ev.Model, Valid: true}
	}
	if ev.StatusCode != 0 {
		params.StatusCode = sql.NullInt64{Int64: int64(ev.StatusCode), Valid: true}
	}
	if ev.Usage != nil {
		params.UsageJson = sql.NullString{String: string(ev.Usage), Valid: true}
	}
	return params
}

// withRetry runs fn, retrying SQLITE_BUSY with backoff. Other errors return
// immediately.
func (s *Store) withRetry(ctx context.Context, fn func(*sqlcgen.Queries) error) error {
	backoff := 50 * time.Millisecond
	var err error
	for attempt := range 5 {
		if err = fn(s.queries); err == nil {
			return nil
		}
		if !isBusy(err) || attempt == 4 {
			return err
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(backoff):
		}
		backoff *= 2
	}
	return err
}

func isBusy(err error) bool {
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "database is locked") ||
		strings.Contains(msg, "database table is locked") ||
		strings.Contains(msg, "sqlite_busy")
}

// BatchSink adapts the store to capture.Sink, batching events into
// transactions of up to batchSize or flushInterval, whichever comes first.
type BatchSink struct {
	ctx      context.Context
	store    *Store
	onError  func(error)
	mu       sync.Mutex
	buf      []capture.Event
	stop     chan struct{}
	done     chan struct{}
	closed   bool
	dropped  int64
	batchMax int
}

// NewBatchSink starts the periodic flusher.
func NewBatchSink(ctx context.Context, store *Store, onError func(error)) *BatchSink {
	b := &BatchSink{
		ctx: ctx, store: store, onError: onError,
		stop: make(chan struct{}), done: make(chan struct{}), batchMax: 100,
	}
	go b.flushLoop(ctx)
	return b
}

func (b *BatchSink) flushLoop(ctx context.Context) {
	defer close(b.done)
	ticker := time.NewTicker(200 * time.Millisecond)
	defer ticker.Stop()
	for {
		select {
		case <-ticker.C:
			b.flush(ctx)
		case <-b.stop:
			return
		}
	}
}

// Write buffers one event, flushing when the batch is full. It never
// returns an error: failures are reported via onError and counted as drops,
// so storage problems cannot stall forwarding.
func (b *BatchSink) Write(ev capture.Event) error {
	b.mu.Lock()
	b.buf = append(b.buf, ev)
	full := len(b.buf) >= b.batchMax
	b.mu.Unlock()
	if full {
		b.flush(b.ctx)
	}
	return nil
}

func (b *BatchSink) flush(ctx context.Context) {
	b.mu.Lock()
	events := b.buf
	b.buf = nil
	b.mu.Unlock()
	if len(events) == 0 {
		return
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
	defer cancel()
	if err := b.store.InsertEvents(ctx, events); err != nil {
		b.mu.Lock()
		b.dropped += int64(len(events))
		b.mu.Unlock()
		if b.onError != nil {
			b.onError(err)
		}
	}
}

// Dropped returns how many events failed to persist after retries.
func (b *BatchSink) Dropped() int64 {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.dropped
}

// Close stops the flusher and writes any buffered events.
func (b *BatchSink) Close() error {
	b.mu.Lock()
	if b.closed {
		b.mu.Unlock()
		return nil
	}
	b.closed = true
	b.mu.Unlock()
	close(b.stop)
	<-b.done
	b.flush(b.ctx)
	return nil
}
