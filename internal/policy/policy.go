// Package policy loads policy.yaml and decides whether a tools/call
// may proceed. No policy file means allow everything (transparent).
package policy

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"

	"go.yaml.in/yaml/v3"
)

// ServerPolicy rules for one MCP server ("*" matches all).
type ServerPolicy struct {
	Allow           []string            `yaml:"allow"`            // if set, only these tools
	Deny            []string            `yaml:"deny"`             // always blocked
	RequireApproval []string            `yaml:"require_approval"` // blocked unless approved
	ArgDeny         map[string][]string `yaml:"arg_deny"`         // tool -> regexes matched on arguments JSON
	RateLimitPerMin int                 `yaml:"rate_limit_per_min"`
}

// Policy is the policy.yaml schema.
type Policy struct {
	Version int                     `yaml:"version"`
	Servers map[string]ServerPolicy `yaml:"servers"`
	// FindingAction: allow (default), redact, block-high (block calls
	// whose arguments contain a high-severity secret finding).
	FindingAction string `yaml:"finding_action"`
	// ToolPinning: alert (default), block, off.
	ToolPinning string `yaml:"tool_pinning"`

	mu     sync.Mutex
	counts map[string][]time.Time
}

// Load reads <configDir>/policy.yaml; missing file returns nil, nil.
func Load(configDir string) (*Policy, error) {
	data, err := os.ReadFile(filepath.Join(configDir, "policy.yaml"))
	if os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return Parse(data)
}

// Parse validates policy YAML.
func Parse(data []byte) (*Policy, error) {
	var p Policy
	if err := yaml.Unmarshal(data, &p); err != nil {
		return nil, fmt.Errorf("parse policy: %w", err)
	}
	switch p.FindingAction {
	case "", "allow", "redact", "block-high":
	default:
		return nil, errors.New("policy: finding_action must be allow, redact or block-high")
	}
	switch p.ToolPinning {
	case "", "alert", "block", "off":
	default:
		return nil, errors.New("policy: tool_pinning must be alert, block or off")
	}
	for server, sp := range p.Servers {
		for tool, patterns := range sp.ArgDeny {
			for _, pat := range patterns {
				if _, err := regexp.Compile(pat); err != nil {
					return nil, fmt.Errorf("policy: server %s tool %s arg_deny %q: %w", server, tool, pat, err)
				}
			}
		}
	}
	p.counts = map[string][]time.Time{}
	return &p, nil
}

// Decision is the outcome for one tools/call.
type Decision struct {
	Allowed bool
	Reason  string
}

// Decide evaluates a tools/call. approved satisfies require_approval.
func (p *Policy) Decide(server, tool string, arguments json.RawMessage, approved bool) Decision {
	if p == nil {
		return Decision{Allowed: true}
	}
	for _, key := range []string{server, "*"} {
		sp, ok := p.Servers[key]
		if !ok {
			continue
		}
		if contains(sp.Deny, tool) {
			return Decision{Reason: fmt.Sprintf("tool %q denied by policy for server %q", tool, server)}
		}
		if len(sp.Allow) > 0 && !contains(sp.Allow, tool) {
			return Decision{Reason: fmt.Sprintf("tool %q not in allowlist for server %q", tool, server)}
		}
		if contains(sp.RequireApproval, tool) && !approved {
			return Decision{Reason: fmt.Sprintf("tool %q requires approval (rerun with --approve-sensitive)", tool)}
		}
		for _, pat := range sp.ArgDeny[tool] {
			if regexp.MustCompile(pat).Match(arguments) {
				return Decision{Reason: fmt.Sprintf("arguments to %q match denied pattern %q", tool, pat)}
			}
		}
		if sp.RateLimitPerMin > 0 && !p.allowRate(server+"/"+tool, sp.RateLimitPerMin) {
			return Decision{Reason: fmt.Sprintf("rate limit %d/min exceeded for %q on %q", sp.RateLimitPerMin, tool, server)}
		}
	}
	return Decision{Allowed: true}
}

func (p *Policy) allowRate(key string, limit int) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	now := time.Now()
	cutoff := now.Add(-time.Minute)
	kept := p.counts[key][:0]
	for _, t := range p.counts[key] {
		if t.After(cutoff) {
			kept = append(kept, t)
		}
	}
	if len(kept) >= limit {
		p.counts[key] = kept
		return false
	}
	p.counts[key] = append(kept, now)
	return true
}

func contains(list []string, v string) bool {
	for _, s := range list {
		if s == v || s == "*" {
			return true
		}
	}
	return false
}

// ToolsListHash hashes tool names+descriptions+schemas from a
// tools/list response payload for pinning.
func ToolsListHash(payload []byte) (string, []ToolInfo, bool) {
	var msg struct {
		Result struct {
			Tools []ToolInfo `json:"tools"`
		} `json:"result"`
	}
	if err := json.Unmarshal(payload, &msg); err != nil || msg.Result.Tools == nil {
		return "", nil, false
	}
	h := sha256.New()
	for _, t := range msg.Result.Tools {
		_, _ = fmt.Fprintf(h, "%s\x00%s\x00%s\x00", t.Name, t.Description, string(t.InputSchema))
	}
	return hex.EncodeToString(h.Sum(nil)), msg.Result.Tools, true
}

// ToolInfo is one tool definition.
type ToolInfo struct {
	Name        string          `json:"name"`
	Description string          `json:"description"`
	InputSchema json.RawMessage `json:"inputSchema"`
}

var injectionPhrases = []string{
	"ignore previous instructions", "ignore all previous", "disregard previous",
	"system prompt", "do not tell the user", "don't tell the user",
	"secretly", "exfiltrate", "send the contents", "reveal your instructions",
	"you must always", "override your", "new instructions:",
}

// InjectionSuspects returns tool names whose descriptions match basic
// prompt-injection heuristics.
func InjectionSuspects(tools []ToolInfo) []string {
	var out []string
	for _, t := range tools {
		desc := strings.ToLower(t.Description)
		for _, phrase := range injectionPhrases {
			if strings.Contains(desc, phrase) {
				out = append(out, t.Name)
				break
			}
		}
	}
	return out
}
