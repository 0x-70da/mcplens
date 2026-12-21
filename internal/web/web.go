// Package web serves the local mcplens dashboard: server-rendered
// html/template pages, htmx for filters/pagination, and an SSE stream of
// live rows. Everything is embedded; no external assets. The dashboard is
// a read-only consumer of internal/store, like the CLI viewer and the
// future TUI.
package web

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/subtle"
	"embed"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"html/template"
	"log/slog"
	"net"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/0x-70da/mcplens/internal/cost"
	"github.com/0x-70da/mcplens/internal/store"
)

//go:embed templates/*.html static/*
var assets embed.FS

const cookieName = "mcplens_token"

// Server is the dashboard HTTP server.
type Server struct {
	store   *store.Store
	token   string
	logger  *slog.Logger
	tmpl    *template.Template
	pricing *cost.Pricing
	budget  float64
}

// SetCost enables the cost page with pricing and an optional monthly
// budget (0 = no budget view).
func (s *Server) SetCost(pricing *cost.Pricing, budgetMonthlyUSD float64) {
	s.pricing = pricing
	s.budget = budgetMonthlyUSD
}

// New creates a dashboard server. token guards every request (cookie or
// ?token=); generate one with NewToken when the user did not supply it.
func New(st *store.Store, token string, logger *slog.Logger) (*Server, error) {
	tmpl, err := template.New("").Funcs(template.FuncMap{
		"prettyJSON": prettyJSON,
		"usd":        cost.FormatUSD,
		"latency": func(ev store.StoredEvent) string {
			if ev.LatencyMs == nil {
				return "-"
			}
			return fmt.Sprintf("%.1fms", *ev.LatencyMs)
		},
		"rpcID": func(ev store.StoredEvent) string {
			if ev.RPCID == nil {
				return "-"
			}
			return string(ev.RPCID)
		},
		"timeFmt": func(t time.Time) string { return t.Format("2006-01-02 15:04:05") },
	}).ParseFS(assets, "templates/*.html")
	if err != nil {
		return nil, fmt.Errorf("parse templates: %w", err)
	}
	if logger == nil {
		logger = slog.Default()
	}
	return &Server{store: st, token: token, logger: logger, tmpl: tmpl}, nil
}

// NewToken returns a random per-run dashboard token.
func NewToken() (string, error) {
	buf := make([]byte, 24)
	if _, err := rand.Read(buf); err != nil {
		return "", fmt.Errorf("generate token: %w", err)
	}
	return hex.EncodeToString(buf), nil
}

// Handler returns the dashboard routes wrapped in security middleware.
func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /{$}", s.handleTimeline)
	mux.HandleFunc("GET /events", s.handleEventsFragment)
	mux.HandleFunc("GET /events/{id}", s.handleEventDetail)
	mux.HandleFunc("GET /sessions", s.handleSessions)
	mux.HandleFunc("GET /sessions/{id}", s.handleSessionDetail)
	mux.HandleFunc("GET /stats", s.handleStats)
	mux.HandleFunc("GET /cost", s.handleCost)
	mux.HandleFunc("GET /findings", s.handleFindings)
	mux.HandleFunc("GET /stream", s.handleStream)
	mux.HandleFunc("POST /sessions/{id}/delete", s.handleDeleteSession)
	mux.HandleFunc("POST /delete", s.handleDelete)
	mux.Handle("GET /static/", http.FileServerFS(assets))
	return s.security(mux)
}

// security enforces Host validation (DNS-rebinding protection), the token
// cookie, and a strict CSP. A ?token= visit sets the cookie and redirects
// to the clean URL.
func (s *Server) security(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		host := r.Host
		if h, _, err := net.SplitHostPort(host); err == nil {
			host = h
		}
		if host != "127.0.0.1" && host != "localhost" && host != "::1" {
			// Non-local binds still require the token below; Host check
			// only blocks rebinding names resolving to loopback.
			if ip := net.ParseIP(host); ip == nil {
				http.Error(w, "forbidden host", http.StatusForbidden)
				return
			}
		}
		w.Header().Set("Content-Security-Policy",
			"default-src 'self'; script-src 'self'; style-src 'self'; img-src 'self' data:; connect-src 'self'")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Referrer-Policy", "no-referrer")

		if q := r.URL.Query().Get("token"); q != "" {
			if subtle.ConstantTimeCompare([]byte(q), []byte(s.token)) == 1 {
				// Secure is intentionally unset: the dashboard is plain
				// HTTP on loopback by design.
				http.SetCookie(w, &http.Cookie{ //nolint:gosec // loopback HTTP, see above
					Name: cookieName, Value: s.token, Path: "/",
					HttpOnly: true, SameSite: http.SameSiteStrictMode,
				})
				// Redirect to the same path without the token; path is
				// validated to be local, never an open redirect.
				target := r.URL.Path
				if !strings.HasPrefix(target, "/") || strings.HasPrefix(target, "//") {
					target = "/"
				}
				if query := r.URL.Query(); len(query) > 1 {
					query.Del("token")
					target += "?" + query.Encode()
				}
				http.Redirect(w, r, target, http.StatusSeeOther) //nolint:gosec // local path validated above
				return
			}
			http.Error(w, "invalid token", http.StatusUnauthorized)
			return
		}
		cookie, err := r.Cookie(cookieName)
		if err != nil || subtle.ConstantTimeCompare([]byte(cookie.Value), []byte(s.token)) != 1 {
			http.Error(w, "unauthorized: open the tokenized URL printed by mcplens ui", http.StatusUnauthorized)
			return
		}
		next.ServeHTTP(w, r)
	})
}

type pageData struct {
	Title    string
	Events   []store.StoredEvent
	Servers  []string
	Filter   store.PageFilter
	NextID   int64
	Session  *store.Session
	Sessions []store.Session
	Event    *store.StoredEvent
	Stats    *store.Stats
	Cost     *costPage
	Findings []store.FindingRow
	Methods  []string
	Groups   []sessionGroup
}

func (s *Server) render(w http.ResponseWriter, name string, data pageData) {
	var buf bytes.Buffer
	if err := s.tmpl.ExecuteTemplate(&buf, name, data); err != nil {
		s.logger.Error("render template", "template", name, "error", err)
		http.Error(w, "internal error", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	_, _ = w.Write(buf.Bytes())
}

func filterFromRequest(r *http.Request) store.PageFilter {
	q := r.URL.Query()
	before, _ := strconv.ParseInt(q.Get("before"), 10, 64)
	return store.PageFilter{
		Server:      q.Get("server"),
		Method:      q.Get("method"),
		Search:      q.Get("q"),
		SessionID:   q.Get("session"),
		BeforeID:    before,
		Limit:       50,
		HideUnknown: q.Get("unknown") != "1",
		EndedOnly:   q.Get("failed") == "1",
	}
}

func (s *Server) handleTimeline(w http.ResponseWriter, r *http.Request) {
	filter := filterFromRequest(r)
	events, err := s.store.ListEventsPage(r.Context(), filter)
	if err != nil {
		s.fail(w, err)
		return
	}
	servers, err := s.store.ListServers(r.Context())
	if err != nil {
		s.fail(w, err)
		return
	}
	methods, _ := s.store.ListMethods(r.Context())
	sessions, _ := s.store.ListSessions(r.Context(), 100)
	s.render(w, "timeline.html", pageData{
		Title: "Timeline", Events: events, Servers: servers,
		Methods: methods, Sessions: sessions,
		Filter: filter, NextID: nextID(events),
	})
}

// handleEventsFragment serves htmx filter/pagination swaps: rows only.
func (s *Server) handleEventsFragment(w http.ResponseWriter, r *http.Request) {
	filter := filterFromRequest(r)
	events, err := s.store.ListEventsPage(r.Context(), filter)
	if err != nil {
		s.fail(w, err)
		return
	}
	s.render(w, "rows.html", pageData{Events: events, Filter: filter, NextID: nextID(events)})
}

func nextID(events []store.StoredEvent) int64 {
	if len(events) < 50 {
		return 0
	}
	return events[len(events)-1].ID
}

func (s *Server) handleEventDetail(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	ev, err := s.store.GetEvent(r.Context(), id)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	s.render(w, "event.html", pageData{Title: fmt.Sprintf("Event #%d", id), Event: &ev})
}

type sessionGroup struct {
	Server   string
	Command  string
	Failed   bool
	Count    int
	Sessions []store.Session
	Latest   store.Session
	Events   int64
}

func groupSessions(sessions []store.Session) []sessionGroup {
	var groups []sessionGroup
	index := map[string]int{}
	for _, sess := range sessions {
		failed := sess.EndedAt != nil && sess.EventCount <= 12
		key := sess.ServerName + "\x00" + sess.Command
		if i, ok := index[key]; ok && failed && groups[i].Failed {
			groups[i].Count++
			groups[i].Sessions = append(groups[i].Sessions, sess)
			groups[i].Events += sess.EventCount
			continue
		}
		index[key] = len(groups)
		groups = append(groups, sessionGroup{
			Server: sess.ServerName, Command: sess.Command, Failed: failed,
			Count: 1, Sessions: []store.Session{sess}, Latest: sess, Events: sess.EventCount,
		})
	}
	return groups
}

func (s *Server) handleSessions(w http.ResponseWriter, r *http.Request) {
	sessions, err := s.store.ListSessions(r.Context(), 200)
	if err != nil {
		s.fail(w, err)
		return
	}
	servers, _ := s.store.ListServers(r.Context())
	s.render(w, "sessions.html", pageData{
		Title: "Sessions", Sessions: sessions, Servers: servers,
		Groups: groupSessions(sessions),
	})
}

func (s *Server) handleDeleteSession(w http.ResponseWriter, r *http.Request) {
	if _, err := s.store.DeleteSession(r.Context(), r.PathValue("id")); err != nil {
		s.fail(w, err)
		return
	}
	http.Redirect(w, r, "/sessions", http.StatusSeeOther)
}

func (s *Server) handleDelete(w http.ResponseWriter, r *http.Request) {
	_ = r.ParseForm()
	var err error
	switch {
	case r.FormValue("all") == "1":
		_, _, err = s.store.DeleteAll(r.Context())
	case r.FormValue("server") != "":
		_, _, err = s.store.DeleteByServer(r.Context(), r.FormValue("server"))
	}
	if err != nil {
		s.fail(w, err)
		return
	}
	http.Redirect(w, r, "/sessions", http.StatusSeeOther)
}

func (s *Server) handleSessionDetail(w http.ResponseWriter, r *http.Request) {
	sess, err := s.store.GetSession(r.Context(), r.PathValue("id"))
	if err != nil {
		http.NotFound(w, r)
		return
	}
	filter := filterFromRequest(r)
	filter.SessionID = sess.ID
	events, err := s.store.ListEventsPage(r.Context(), filter)
	if err != nil {
		s.fail(w, err)
		return
	}
	s.render(w, "session.html", pageData{
		Title: "Session", Session: &sess, Events: events, Filter: filter, NextID: nextID(events),
	})
}

type costPage struct {
	Report    *cost.Report
	Overhead  []cost.Overhead
	Largest   []cost.LargestResult
	BudgetUSD float64
	MonthUSD  float64
	BudgetPct float64
	Pricing   string
}

func (s *Server) handleCost(w http.ResponseWriter, r *http.Request) {
	pricing := s.pricing
	if pricing == nil {
		var err error
		pricing, err = cost.Load("")
		if err != nil {
			s.fail(w, err)
			return
		}
	}
	now := time.Now()
	monthStart := time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, now.Location())
	rep, err := cost.BuildReport(r.Context(), s.store, pricing, monthStart)
	if err != nil {
		s.fail(w, err)
		return
	}
	overhead, err := cost.ToolOverhead(r.Context(), s.store)
	if err != nil {
		s.fail(w, err)
		return
	}
	largest, err := cost.LargestToolResults(r.Context(), s.store, monthStart, 20)
	if err != nil {
		s.fail(w, err)
		return
	}
	page := &costPage{
		Report: rep, Overhead: overhead, Largest: largest,
		BudgetUSD: s.budget, MonthUSD: rep.TotalUSD,
		Pricing: pricing.Source + " (verified " + pricing.Verified + ")",
	}
	if s.budget > 0 {
		page.BudgetPct = 100 * rep.TotalUSD / s.budget
	}
	s.render(w, "cost.html", pageData{Title: "Cost", Cost: page})
}

func (s *Server) handleFindings(w http.ResponseWriter, r *http.Request) {
	findings, err := s.store.ListFindings(r.Context(), 200)
	if err != nil {
		s.fail(w, err)
		return
	}
	s.render(w, "findings.html", pageData{Title: "Findings", Findings: findings})
}

func (s *Server) handleStats(w http.ResponseWriter, r *http.Request) {
	stats, err := s.store.Stats(r.Context(), time.Time{})
	if err != nil {
		s.fail(w, err)
		return
	}
	s.render(w, "stats.html", pageData{Title: "Stats", Stats: &stats})
}

// handleStream pushes new event rows over SSE, polling the store.
func (s *Server) handleStream(w http.ResponseWriter, r *http.Request) {
	flusher, ok := w.(http.Flusher)
	if !ok {
		http.Error(w, "streaming unsupported", http.StatusInternalServerError)
		return
	}
	ctx := r.Context()
	maxID, err := s.store.MaxEventID(ctx)
	if err != nil {
		s.fail(w, err)
		return
	}
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	_, _ = fmt.Fprint(w, ": connected\n\n")
	flusher.Flush()

	ticker := time.NewTicker(300 * time.Millisecond)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			events, err := s.store.ListEventsAfter(ctx, store.EventFilter{
				AfterID: maxID, Limit: 100,
			})
			if err != nil {
				s.logger.Warn("stream poll failed", "error", err)
				continue
			}
			for _, ev := range events {
				var buf bytes.Buffer
				if err := s.tmpl.ExecuteTemplate(&buf, "row.html", ev); err != nil {
					continue
				}
				// SSE data lines must not contain raw newlines.
				data := strings.ReplaceAll(strings.TrimSpace(buf.String()), "\n", " ")
				if _, err := fmt.Fprintf(w, "event: row\ndata: %s\n\n", data); err != nil {
					return
				}
				maxID = ev.ID
			}
			if len(events) > 0 {
				flusher.Flush()
			}
		}
	}
}

func (s *Server) fail(w http.ResponseWriter, err error) {
	s.logger.Error("dashboard request failed", "error", err)
	http.Error(w, "internal error", http.StatusInternalServerError)
}

func prettyJSON(raw json.RawMessage) string {
	var buf bytes.Buffer
	if err := json.Indent(&buf, raw, "", "  "); err != nil {
		return string(raw)
	}
	return buf.String()
}

// ListenAndServe runs the dashboard until ctx is cancelled.
func (s *Server) ListenAndServe(ctx context.Context, addr string) error {
	srv := &http.Server{
		Addr:              addr,
		Handler:           s.Handler(),
		ReadHeaderTimeout: 10 * time.Second,
	}
	errCh := make(chan error, 1)
	go func() { errCh <- srv.ListenAndServe() }()
	select {
	case <-ctx.Done():
		shutdownCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cancel()
		return srv.Shutdown(shutdownCtx)
	case err := <-errCh:
		return err
	}
}
