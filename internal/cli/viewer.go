package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/0x-70da/mcplens/internal/store"
)

func (a *app) openStore(ctx context.Context) (*store.Store, error) {
	return store.Open(ctx, a.dbPath())
}

// parseSince accepts durations like 24h/30m and day counts like 7d.
func parseSince(value string) (time.Time, error) {
	if value == "" {
		return time.Time{}, nil
	}
	if days, ok := strings.CutSuffix(value, "d"); ok {
		n, err := strconv.Atoi(days)
		if err != nil || n < 0 {
			return time.Time{}, fmt.Errorf("invalid --since %q (want e.g. 24h or 7d)", value)
		}
		return time.Now().AddDate(0, 0, -n), nil
	}
	d, err := time.ParseDuration(value)
	if err != nil || d < 0 {
		return time.Time{}, fmt.Errorf("invalid --since %q (want e.g. 24h or 7d)", value)
	}
	return time.Now().Add(-d), nil
}

func formatEventLine(ev store.StoredEvent) string {
	latency := "-"
	if ev.LatencyMs != nil {
		latency = fmt.Sprintf("%.1fms", *ev.LatencyMs)
	}
	rpcID := "-"
	if ev.RPCID != nil {
		rpcID = string(ev.RPCID)
	}
	method := ev.Method
	if method == "" {
		method = "-"
	}
	return fmt.Sprintf("#%d %s %-16s %s %-12s %-28s id=%s %s %dB",
		ev.ID, ev.Time.Format("2006-01-02 15:04:05"), ev.ServerName,
		ev.Direction, ev.Kind, method, rpcID, latency, ev.SizeBytes)
}

func newLogsCmd(ctx context.Context, a *app) *cobra.Command {
	var (
		follow bool
		server string
		method string
		since  string
		limit  int
		asJSON bool
	)
	cmd := &cobra.Command{
		Use:   "logs [--follow] [--server name] [--method m] [--since 24h]",
		Short: "Show captured traffic events",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			sinceTime, err := parseSince(since)
			if err != nil {
				return err
			}
			st, err := a.openStore(ctx)
			if err != nil {
				return err
			}
			defer func() { _ = st.Close() }()
			filter := store.EventFilter{
				Server: server, Method: method, Since: sinceTime, Limit: limit,
			}
			printEvents := func(events []store.StoredEvent) error {
				for _, ev := range events {
					if asJSON {
						encoded, err := json.Marshal(ev.Event)
						if err != nil {
							return err
						}
						if _, err := fmt.Fprintln(cmd.OutOrStdout(), string(encoded)); err != nil {
							return err
						}
					} else if _, err := fmt.Fprintln(cmd.OutOrStdout(), formatEventLine(ev)); err != nil {
						return err
					}
				}
				return nil
			}
			if !follow {
				events, err := st.ListEvents(ctx, filter)
				if err != nil {
					return err
				}
				// Newest first from the store; print oldest first.
				for i, j := 0, len(events)-1; i < j; i, j = i+1, j-1 {
					events[i], events[j] = events[j], events[i]
				}
				return printEvents(events)
			}
			// Follow: start from the newest existing event, poll for more.
			maxID, err := st.MaxEventID(ctx)
			if err != nil {
				return err
			}
			filter.AfterID = maxID
			filter.Limit = 500
			ticker := time.NewTicker(300 * time.Millisecond)
			defer ticker.Stop()
			for {
				select {
				case <-ctx.Done():
					return nil
				case <-ticker.C:
					events, err := st.ListEventsAfter(ctx, filter)
					if err != nil {
						return err
					}
					if err := printEvents(events); err != nil {
						return err
					}
					if len(events) > 0 {
						filter.AfterID = events[len(events)-1].ID
					}
				}
			}
		},
	}
	flags := cmd.Flags()
	flags.BoolVar(&follow, "follow", false, "keep printing new events as they arrive")
	flags.StringVar(&server, "server", "", "only events from this server name")
	flags.StringVar(&method, "method", "", "only events with this method")
	flags.StringVar(&since, "since", "", "only events newer than this (e.g. 24h, 7d)")
	flags.IntVar(&limit, "limit", 50, "maximum events to show")
	flags.BoolVar(&asJSON, "json", false, "print events as JSON lines")
	return cmd
}

func newSessionsCmd(ctx context.Context, a *app) *cobra.Command {
	var limit int
	cmd := &cobra.Command{
		Use:   "sessions [--limit n]",
		Short: "List wrapped sessions",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			st, err := a.openStore(ctx)
			if err != nil {
				return err
			}
			defer func() { _ = st.Close() }()
			sessions, err := st.ListSessions(ctx, limit)
			if err != nil {
				return err
			}
			for _, sess := range sessions {
				ended := "running"
				if sess.EndedAt != nil {
					ended = sess.EndedAt.Format("15:04:05")
				}
				if _, err := fmt.Fprintf(cmd.OutOrStdout(), "%s  %-16s %s -> %s  %d events  %s\n",
					sess.ID, sess.ServerName,
					sess.StartedAt.Format("2006-01-02 15:04:05"), ended,
					sess.EventCount, sess.Command); err != nil {
					return err
				}
			}
			return nil
		},
	}
	cmd.Flags().IntVar(&limit, "limit", 20, "maximum sessions to show")
	return cmd
}

func newShowCmd(ctx context.Context, a *app) *cobra.Command {
	return &cobra.Command{
		Use:   "show <event-id>",
		Short: "Show one captured event with its full payload",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			id, err := strconv.ParseInt(args[0], 10, 64)
			if err != nil {
				return fmt.Errorf("invalid event id %q", args[0])
			}
			st, err := a.openStore(ctx)
			if err != nil {
				return err
			}
			defer func() { _ = st.Close() }()
			ev, err := st.GetEvent(ctx, id)
			if err != nil {
				return err
			}
			out := cmd.OutOrStdout()
			if _, err := fmt.Fprintln(out, formatEventLine(ev)); err != nil {
				return err
			}
			if _, err := fmt.Fprintf(out, "session: %s\npayload:\n", ev.SessionID); err != nil {
				return err
			}
			var pretty bytes.Buffer
			if err := json.Indent(&pretty, ev.Payload, "", "  "); err != nil {
				pretty.Write(ev.Payload)
			}
			_, err = fmt.Fprintln(out, pretty.String())
			return err
		},
	}
}

func newStatsCmd(ctx context.Context, a *app) *cobra.Command {
	var since string
	cmd := &cobra.Command{
		Use:   "stats [--since 24h]",
		Short: "Calls per method, error rate and latency percentiles",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			sinceTime, err := parseSince(since)
			if err != nil {
				return err
			}
			st, err := a.openStore(ctx)
			if err != nil {
				return err
			}
			defer func() { _ = st.Close() }()
			stats, err := st.Stats(ctx, sinceTime)
			if err != nil {
				return err
			}
			out := cmd.OutOrStdout()
			for _, m := range stats.ByMethod {
				if _, err := fmt.Fprintf(out, "%-32s %6d calls  %d errors\n",
					m.Method, m.Calls, m.Errors); err != nil {
					return err
				}
			}
			errorRate := 0.0
			if stats.TotalCalls > 0 {
				errorRate = 100 * float64(stats.Errors) / float64(stats.TotalCalls)
			}
			_, err = fmt.Fprintf(out,
				"total: %d calls, %d errors (%.1f%%), latency p50 %.1fms p95 %.1fms (%d samples)\n",
				stats.TotalCalls, stats.Errors, errorRate, stats.P50Ms, stats.P95Ms, stats.Samples)
			return err
		},
	}
	cmd.Flags().StringVar(&since, "since", "", "only events newer than this (e.g. 24h, 7d)")
	return cmd
}

func newPurgeCmd(ctx context.Context, a *app) *cobra.Command {
	var (
		olderThan string
		yes       bool
	)
	cmd := &cobra.Command{
		Use:   "purge [--older-than 30d] [--yes]",
		Short: "Delete captured events older than a cutoff",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			before, err := parseSince(olderThan)
			if err != nil {
				return err
			}
			if before.IsZero() {
				return errors.New("purge requires --older-than (e.g. 30d)")
			}
			if !yes {
				if _, err := fmt.Fprintf(cmd.OutOrStdout(),
					"Delete events older than %s? Re-run with --yes to confirm.\n",
					before.Format("2006-01-02 15:04:05")); err != nil {
					return err
				}
				return nil
			}
			st, err := a.openStore(ctx)
			if err != nil {
				return err
			}
			defer func() { _ = st.Close() }()
			events, sessions, err := st.Purge(ctx, before)
			if err != nil {
				return err
			}
			_, err = fmt.Fprintf(cmd.OutOrStdout(),
				"purged %d events and %d empty sessions\n", events, sessions)
			return err
		},
	}
	flags := cmd.Flags()
	flags.StringVar(&olderThan, "older-than", "", "delete events older than this (e.g. 30d, 720h)")
	flags.BoolVar(&yes, "yes", false, "confirm deletion")
	return cmd
}
