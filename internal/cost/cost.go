// Package cost prices captured LLM usage and estimates MCP tool
// overhead. Cost is computed on read from stored usage, so updating
// pricing reprices history. Unknown models report tokens with unknown
// cost, never a guessed price.
package cost

import (
	_ "embed"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"go.yaml.in/yaml/v3"
)

//go:embed pricing.yaml
var embeddedPricing []byte

// Price is USD per million tokens.
type Price struct {
	Input      float64 `yaml:"input"`
	Output     float64 `yaml:"output"`
	CacheRead  float64 `yaml:"cache_read"`
	CacheWrite float64 `yaml:"cache_write"`
}

// Pricing is a model price table.
type Pricing struct {
	Version  int              `yaml:"version"`
	Verified string           `yaml:"verified"`
	Models   map[string]Price `yaml:"models"`
	Source   string           `yaml:"-"`
}

// Load returns user pricing.yaml from configDir when present, else the
// embedded snapshot.
func Load(configDir string) (*Pricing, error) {
	userPath := filepath.Join(configDir, "pricing.yaml")
	data, err := os.ReadFile(userPath)
	source := userPath
	if os.IsNotExist(err) {
		data = embeddedPricing
		source = "embedded"
	} else if err != nil {
		return nil, err
	}
	var p Pricing
	if err := yaml.Unmarshal(data, &p); err != nil {
		return nil, fmt.Errorf("parse pricing (%s): %w", source, err)
	}
	p.Source = source
	return &p, nil
}

// Lookup finds a price by model id, tolerating date suffixes
// (claude-sonnet-4-5-20250929) and provider prefixes.
func (p *Pricing) Lookup(model string) (Price, bool) {
	m := strings.ToLower(strings.TrimSpace(model))
	if price, ok := p.Models[m]; ok {
		return price, true
	}
	// Strip provider prefix like anthropic/ or openai/.
	if i := strings.LastIndex(m, "/"); i >= 0 {
		m = m[i+1:]
		if price, ok := p.Models[m]; ok {
			return price, true
		}
	}
	// Longest known prefix match (dated model ids).
	best := ""
	for name := range p.Models {
		if strings.HasPrefix(m, name) && len(name) > len(best) {
			best = name
		}
	}
	if best != "" {
		return p.Models[best], true
	}
	return Price{}, false
}

// Usage is normalized token usage across providers.
type Usage struct {
	Input      int64
	Output     int64
	CacheRead  int64
	CacheWrite int64
}

// Total tokens.
func (u Usage) Total() int64 { return u.Input + u.Output + u.CacheRead + u.CacheWrite }

// ParseUsage normalizes Anthropic and OpenAI usage objects.
func ParseUsage(raw json.RawMessage) Usage {
	var u struct {
		// Anthropic
		InputTokens              int64 `json:"input_tokens"`
		OutputTokens             int64 `json:"output_tokens"`
		CacheReadInputTokens     int64 `json:"cache_read_input_tokens"`
		CacheCreationInputTokens int64 `json:"cache_creation_input_tokens"`
		// OpenAI chat completions
		PromptTokens        int64 `json:"prompt_tokens"`
		CompletionTokens    int64 `json:"completion_tokens"`
		PromptTokensDetails struct {
			CachedTokens     int64 `json:"cached_tokens"`
			CacheWriteTokens int64 `json:"cache_write_tokens"`
		} `json:"prompt_tokens_details"`
		// OpenAI responses
		InputTokensDetails struct {
			CachedTokens     int64 `json:"cached_tokens"`
			CacheWriteTokens int64 `json:"cache_write_tokens"`
		} `json:"input_tokens_details"`
	}
	_ = json.Unmarshal(raw, &u)
	out := Usage{
		Input:      u.InputTokens,
		Output:     u.OutputTokens,
		CacheRead:  u.CacheReadInputTokens,
		CacheWrite: u.CacheCreationInputTokens,
	}
	if u.PromptTokens > 0 {
		// OpenAI prompt_tokens includes cached tokens; split them out.
		out.CacheRead = u.PromptTokensDetails.CachedTokens
		out.CacheWrite = u.PromptTokensDetails.CacheWriteTokens
		out.Input = max(u.PromptTokens-out.CacheRead-out.CacheWrite, 0)
		out.Output = u.CompletionTokens
	}
	if u.InputTokensDetails.CachedTokens > 0 || u.InputTokensDetails.CacheWriteTokens > 0 {
		out.CacheRead = u.InputTokensDetails.CachedTokens
		out.CacheWrite = u.InputTokensDetails.CacheWriteTokens
		out.Input = max(u.InputTokens-out.CacheRead-out.CacheWrite, 0)
	}
	return out
}

// CostUSD prices one usage. ok=false when the model is unknown.
func (p *Pricing) CostUSD(model string, u Usage) (float64, bool) {
	price, ok := p.Lookup(model)
	if !ok {
		return 0, false
	}
	const perMillion = 1_000_000.0
	cost := float64(u.Input)*price.Input +
		float64(u.Output)*price.Output +
		float64(u.CacheRead)*price.CacheRead +
		float64(u.CacheWrite)*price.CacheWrite
	return cost / perMillion, true
}

// EstimateTokens approximates tokens in text/JSON as chars/4. Always
// present results as estimates (~).
func EstimateTokens(sizeBytes int) int64 {
	return int64(sizeBytes) / 4
}

// FormatUSD renders a cost for humans.
func FormatUSD(v float64) string {
	switch {
	case v == 0:
		return "$0"
	case v < 0.01:
		return fmt.Sprintf("$%.4f", v)
	case v < 100:
		return fmt.Sprintf("$%.2f", v)
	default:
		return fmt.Sprintf("$%.0f", v)
	}
}
