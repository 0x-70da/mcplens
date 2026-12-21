// Package detect scans captured payloads for secrets and PII.
// Detection is local, regex + entropy based, and never blocks traffic
// by itself; modes decide what happens to findings (MVP 7 wires block).
package detect

import (
	"encoding/base64"
	"math"
	"regexp"
	"strings"
)

// Severity of a finding.
type Severity string

// Severities.
const (
	High   Severity = "high"
	Medium Severity = "medium"
	Low    Severity = "low"
)

// Finding is one detected secret/PII occurrence. Preview is masked;
// the raw value is never stored.
type Finding struct {
	RuleID   string
	Severity Severity
	Start    int
	End      int
	Preview  string
}

type rule struct {
	id       string
	severity Severity
	re       *regexp.Regexp
	entropy  float64  // minimum Shannon entropy of match, 0 = skip
	hints    []string // lowercase substrings, any must be present
}

var rules = []rule{
	{"aws-access-key", High, regexp.MustCompile(`\b(AKIA|ASIA)[0-9A-Z]{16}\b`), 0, []string{"akia", "asia"}},
	{"github-token", High, regexp.MustCompile(`\b(ghp|gho|ghu|ghs|ghr)_[A-Za-z0-9]{36,}\b|\bgithub_pat_[A-Za-z0-9_]{22,}\b`), 0, []string{"ghp_", "gho_", "github_pat_"}},
	{"anthropic-key", High, regexp.MustCompile(`\bsk-ant-[A-Za-z0-9_-]{20,}\b`), 0, []string{"sk-ant-"}},
	{"openai-key", High, regexp.MustCompile(`\bsk-(proj-)?[A-Za-z0-9_-]{20,}\b`), 3.5, []string{"sk-"}},
	{"google-api-key", High, regexp.MustCompile(`\bAIza[0-9A-Za-z_-]{35}\b`), 0, []string{"aiza"}},
	{"slack-token", High, regexp.MustCompile(`\bxox[baprs]-[A-Za-z0-9-]{10,}\b`), 0, []string{"xox"}},
	{"stripe-key", High, regexp.MustCompile(`\b[rs]k_(live|test)_[A-Za-z0-9]{16,}\b`), 0, []string{"k_live_", "k_test_"}},
	{"private-key", High, regexp.MustCompile(`-----BEGIN (RSA |EC |OPENSSH |PGP )?PRIVATE KEY-----`), 0, []string{"private key"}},
	{"jwt", Medium, regexp.MustCompile(`\beyJ[A-Za-z0-9_-]{10,}\.eyJ[A-Za-z0-9_-]{10,}\.[A-Za-z0-9_-]{10,}\b`), 0, []string{"eyj"}},
	{"connection-string", High, regexp.MustCompile(`\b(postgres|postgresql|mysql|mongodb(\+srv)?|redis|amqp)://[^/\s:@"']+:[^/\s@"']+@`), 0, []string{"://"}},
	{"bearer-token", Medium, regexp.MustCompile(`(?i)\bBearer\s+[A-Za-z0-9._-]{20,}`), 3.5, []string{"bearer"}},
	{"generic-api-key", Medium, regexp.MustCompile(`(?i)\b(api[_-]?key|secret|token|password)\b\s*[:=]\s*["']?([A-Za-z0-9._-]{16,})`), 3.5, []string{"key", "secret", "token", "password"}},
	{"email", Low, regexp.MustCompile(`\b[A-Za-z0-9._%+-]+@[A-Za-z0-9.-]+\.[A-Za-z]{2,}\b`), 0, []string{"@"}},
	{"phone", Low, regexp.MustCompile(`\+[1-9]\d{1,2}[\s-]?\(?\d{3}\)?[\s-]?\d{3}[\s-]?\d{4}\b`), 0, []string{"+"}},
	{"credit-card", Medium, regexp.MustCompile(`\b(?:\d[ -]?){13,16}\b`), 0, []string{"4", "5", "3", "6"}},
}

// stopwords suppress generic matches that are clearly placeholders.
var stopwords = []string{
	"placeholder", "your-", "your_", "xxxx", "changeme",
	"redacted", "testtest", "000000", "1234567890",
}

// Scan returns findings in payload, de-overlapped (earliest/highest
// severity wins).
var b64Re = regexp.MustCompile(`[A-Za-z0-9+/]{40,}={0,2}`)

// Scan returns findings in payload, including secrets hidden inside
// base64 blobs (e.g. MCP resource blobs) and UTF-16LE text (Windows
// files), de-overlapped.
func Scan(payload []byte) []Finding {
	out := scanText(string(payload))
	// UTF-16LE: strip NUL bytes and rescan.
	if stripped := stripNULs(payload); len(stripped) < len(payload) {
		out = append(out, scanText(string(stripped))...)
	}
	// Base64 blobs: decode candidates and rescan (recursion depth 1 via
	// scanText on decoded text, which may itself be UTF-16LE).
	for _, blob := range b64Re.FindAll(payload, -1) {
		decoded, err := base64.StdEncoding.DecodeString(string(blob))
		if err != nil || len(decoded) == 0 {
			continue
		}
		out = append(out, scanText(string(decoded))...)
		if stripped := stripNULs(decoded); len(stripped) < len(decoded) {
			out = append(out, scanText(string(stripped))...)
		}
	}
	return dedupe(out)
}

func stripNULs(b []byte) []byte {
	out := b[:0:0]
	for _, c := range b {
		if c != 0 {
			out = append(out, c)
		}
	}
	return out
}

func scanText(text string) []Finding {
	lower := strings.ToLower(text)
	var out []Finding
	for _, r := range rules {
		if len(r.hints) > 0 {
			hit := false
			for _, h := range r.hints {
				if strings.Contains(lower, h) {
					hit = true
					break
				}
			}
			if !hit {
				continue
			}
		}
		for _, loc := range r.re.FindAllStringIndex(text, -1) {
			match := text[loc[0]:loc[1]]
			if r.id == "credit-card" && !luhnValid(match) {
				continue
			}
			if r.entropy > 0 && shannon(match) < r.entropy {
				continue
			}
			if isStopword(match) {
				continue
			}
			out = append(out, Finding{
				RuleID: r.id, Severity: r.severity,
				Start: loc[0], End: loc[1], Preview: Mask(match),
			})
		}
	}
	return out
}

func dedupe(in []Finding) []Finding {
	var out []Finding
	for _, f := range in {
		overlap := false
		for i, o := range out {
			if f.Start < o.End && o.Start < f.End {
				overlap = true
				if severityRank(f.Severity) > severityRank(o.Severity) {
					out[i] = f
				}
				break
			}
		}
		if !overlap {
			out = append(out, f)
		}
	}
	return out
}

func severityRank(s Severity) int {
	switch s {
	case High:
		return 3
	case Medium:
		return 2
	case Low:
		return 1
	default:
		return 0
	}
}

func isStopword(match string) bool {
	lower := strings.ToLower(match)
	for _, w := range stopwords {
		if strings.Contains(lower, w) {
			return true
		}
	}
	return false
}

// Mask renders a preview that never reveals the secret: first 4 chars
// for long values, fully masked otherwise. Emails keep the domain.
func Mask(match string) string {
	if i := strings.LastIndex(match, "@"); i > 0 && !strings.Contains(match, "://") {
		local := match[:i]
		if len(local) > 2 {
			local = local[:2] + "***"
		} else {
			local = "***"
		}
		return local + match[i:]
	}
	if len(match) <= 8 {
		return "***"
	}
	return match[:4] + "***" + match[len(match)-2:]
}

// Redact replaces every finding span with [REDACTED:<rule>].
func Redact(payload []byte, findings []Finding) []byte {
	if len(findings) == 0 {
		return payload
	}
	sorted := append([]Finding(nil), findings...)
	for i := range sorted {
		for j := i + 1; j < len(sorted); j++ {
			if sorted[j].Start < sorted[i].Start {
				sorted[i], sorted[j] = sorted[j], sorted[i]
			}
		}
	}
	var b strings.Builder
	pos := 0
	for _, f := range sorted {
		if f.Start < pos {
			continue
		}
		b.Write(payload[pos:f.Start])
		b.WriteString("[REDACTED:" + f.RuleID + "]")
		pos = f.End
	}
	b.Write(payload[pos:])
	return []byte(b.String())
}

func shannon(s string) float64 {
	counts := map[rune]int{}
	for _, r := range s {
		counts[r]++
	}
	n := float64(len([]rune(s)))
	entropy := 0.0
	for _, c := range counts {
		p := float64(c) / n
		entropy -= p * math.Log2(p)
	}
	return entropy
}

func luhnValid(s string) bool {
	sum, digits := 0, 0
	alt := false
	for i := len(s) - 1; i >= 0; i-- {
		c := s[i]
		if c < '0' || c > '9' {
			continue
		}
		d := int(c - '0')
		digits++
		if alt {
			d *= 2
			if d > 9 {
				d -= 9
			}
		}
		sum += d
		alt = !alt
	}
	return digits >= 13 && digits <= 16 && sum%10 == 0
}
