package cost

import (
	"encoding/json"
	"math"
	"os"
	"testing"
)

func TestParseUsageFixtures(t *testing.T) {
	cases := map[string]Usage{
		"testdata/anthropic_usage.json": {Input: 1000, Output: 500, CacheRead: 2000, CacheWrite: 300},
		"testdata/openai_usage.json":    {Input: 2000, Output: 400, CacheRead: 1000},
		"testdata/responses_usage.json": {Input: 1500, Output: 300, CacheRead: 500},
	}
	for path, want := range cases {
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		if got := ParseUsage(json.RawMessage(data)); got != want {
			t.Errorf("%s: got %+v want %+v", path, got, want)
		}
	}
}

func TestCostUSD(t *testing.T) {
	p, err := Load(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	// Sonnet 5.5: $2/$10, cache read $0.10, write $2.50 per MTok.
	c, ok := p.CostUSD("claude-sonnet-5-5", Usage{Input: 1_000_000, Output: 100_000, CacheRead: 1_000_000, CacheWrite: 100_000})
	if !ok || math.Abs(c-(2+1+0.1+0.25)) > 1e-9 {
		t.Errorf("cost=%v ok=%v", c, ok)
	}
	// Dated id resolves by prefix.
	if _, ok := p.CostUSD("claude-sonnet-4-5-20250929", Usage{Input: 1}); !ok {
		t.Error("dated model should resolve")
	}
	if _, ok := p.CostUSD("some-unknown-model", Usage{Input: 1}); ok {
		t.Error("unknown model must not be priced")
	}
}

func TestUserPricingOverride(t *testing.T) {
	dir := t.TempDir()
	err := os.WriteFile(dir+"/pricing.yaml", []byte("version: 1\nverified: test\nmodels:\n  my-model: {input: 1, output: 2, cache_read: 0, cache_write: 0}\n"), 0o600)
	if err != nil {
		t.Fatal(err)
	}
	p, err := Load(dir)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := p.Lookup("my-model"); !ok {
		t.Error("override model missing")
	}
}
