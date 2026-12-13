package cost

import (
	"context"
	"encoding/json"
	"sort"
	"time"

	"github.com/0x-70da/mcplens/internal/store"
)

// Bucket is aggregated usage+cost for one key (day/model/session).
type Bucket struct {
	Key     string
	Usage   Usage
	CostUSD float64
	Known   bool // false when some requests had unknown pricing
	Count   int
}

// Report aggregates cost since a cutoff.
type Report struct {
	TotalUSD   float64
	TotalUsage Usage
	Requests   int
	Unknown    int // requests with unknown model pricing
	ByDay      []Bucket
	ByModel    []Bucket
	BySession  []Bucket
}

// BuildReport aggregates usage events since cutoff.
func BuildReport(ctx context.Context, st *store.Store, pricing *Pricing, since time.Time) (*Report, error) {
	rows, err := st.UsageEvents(ctx, since)
	if err != nil {
		return nil, err
	}
	rep := &Report{}
	byDay := map[string]*Bucket{}
	byModel := map[string]*Bucket{}
	bySession := map[string]*Bucket{}
	add := func(m map[string]*Bucket, key string, u Usage, c float64, known bool) {
		b, ok := m[key]
		if !ok {
			b = &Bucket{Key: key, Known: true}
			m[key] = b
		}
		b.Usage.Input += u.Input
		b.Usage.Output += u.Output
		b.Usage.CacheRead += u.CacheRead
		b.Usage.CacheWrite += u.CacheWrite
		b.CostUSD += c
		b.Count++
		if !known {
			b.Known = false
		}
	}
	for _, row := range rows {
		u := ParseUsage(json.RawMessage(row.UsageJSON))
		c, known := pricing.CostUSD(row.Model, u)
		rep.Requests++
		rep.TotalUSD += c
		rep.TotalUsage.Input += u.Input
		rep.TotalUsage.Output += u.Output
		rep.TotalUsage.CacheRead += u.CacheRead
		rep.TotalUsage.CacheWrite += u.CacheWrite
		if !known {
			rep.Unknown++
		}
		day := row.Time
		if t, err := time.Parse(time.RFC3339Nano, row.Time); err == nil {
			day = t.Format("2006-01-02")
		}
		model := row.Model
		if model == "" {
			model = "(unknown)"
		}
		add(byDay, day, u, c, known)
		add(byModel, model, u, c, known)
		add(bySession, row.SessionID, u, c, known)
	}
	rep.ByDay = sortedBuckets(byDay, true)
	rep.ByModel = sortedBuckets(byModel, false)
	rep.BySession = sortedBuckets(bySession, false)
	return rep, nil
}

func sortedBuckets(m map[string]*Bucket, byKey bool) []Bucket {
	out := make([]Bucket, 0, len(m))
	for _, b := range m {
		out = append(out, *b)
	}
	sort.Slice(out, func(i, j int) bool {
		if byKey {
			return out[i].Key < out[j].Key
		}
		return out[i].CostUSD > out[j].CostUSD
	})
	return out
}

// Overhead is one server's tool-definition size.
type Overhead struct {
	Server    string
	Tools     int
	SizeBytes int
	EstTokens int64
	LastSeen  string
}

// ToolOverhead reports latest tools/list size per server.
func ToolOverhead(ctx context.Context, st *store.Store) ([]Overhead, error) {
	rows, err := st.LatestToolsList(ctx)
	if err != nil {
		return nil, err
	}
	var out []Overhead
	for _, row := range rows {
		var payload struct {
			Result struct {
				Tools []json.RawMessage `json:"tools"`
			} `json:"result"`
		}
		_ = json.Unmarshal([]byte(row.Payload), &payload)
		out = append(out, Overhead{
			Server:    row.Server,
			Tools:     len(payload.Result.Tools),
			SizeBytes: int(row.SizeBytes),
			EstTokens: EstimateTokens(int(row.SizeBytes)),
			LastSeen:  row.Time,
		})
	}
	return out, nil
}

// LargestResult is one big tool result.
type LargestResult struct {
	EventID   int64
	Time      string
	Server    string
	SizeBytes int
	EstTokens int64
}

// LargestToolResults reports biggest tools/call results since cutoff.
func LargestToolResults(ctx context.Context, st *store.Store, since time.Time, limit int) ([]LargestResult, error) {
	rows, err := st.LargestToolResults(ctx, since, limit)
	if err != nil {
		return nil, err
	}
	var out []LargestResult
	for _, row := range rows {
		out = append(out, LargestResult{
			EventID: row.ID, Time: row.Time, Server: row.Server,
			SizeBytes: int(row.SizeBytes), EstTokens: EstimateTokens(int(row.SizeBytes)),
		})
	}
	return out, nil
}
