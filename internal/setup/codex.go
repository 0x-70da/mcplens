package setup

import (
	"regexp"
	"strconv"
	"strings"
)

// rewriteCodex edits ~/.codex/config.toml line-wise, preserving everything
// else byte-for-byte. Inside [mcp_servers.<name>] sections it rewrites
// command/args (wrap) or url (gateway). Nested tables like
// [mcp_servers.<name>.env] are left alone.
func rewriteCodex(content []byte, reg *Registry) ([]byte, []Change, []string, error) {
	lines := strings.Split(string(content), "\n")
	sectionRe := regexp.MustCompile(`^\s*\[mcp_servers\.("([^"]+)"|([A-Za-z0-9_-]+))\]\s*(#.*)?$`)
	anySectionRe := regexp.MustCompile(`^\s*\[`)
	kvRe := regexp.MustCompile(`^(\s*)(command|args|url)\s*=\s*(.+?)\s*$`)
	providerRe := regexp.MustCompile(`^\s*\[model_providers\.("[^"]+"|[A-Za-z0-9_-]+)\]\s*(#.*)?$`)
	baseURLRe := regexp.MustCompile(`^(\s*)base_url\s*=\s*"([^"]*)"\s*$`)

	type serverState struct {
		name       string
		commandIdx int
		argsIdx    int
		command    string
		args       []string
	}
	var changes []Change
	var skipped []string
	var cur *serverState

	flush := func() {
		if cur == nil || cur.command == "" {
			cur = nil
			return
		}
		if isWrapped([]string{cur.command}) {
			skipped = append(skipped, cur.name+": already wrapped")
			cur = nil
			return
		}
		argv := append([]string{cur.command}, cur.args...)
		lines[cur.commandIdx] = "command = " + tomlString("mcplens")
		argsLine := "args = " + tomlStringArray(wrapArgsStrings(cur.name, argv))
		if cur.argsIdx >= 0 {
			lines[cur.argsIdx] = argsLine
		} else {
			// Insert args right after command.
			lines = append(lines[:cur.commandIdx+1],
				append([]string{argsLine}, lines[cur.commandIdx+1:]...)...)
		}
		changes = append(changes, Change{cur.name, "wrap", strings.Join(argv, " ")})
		cur = nil
	}

	for i := 0; i < len(lines); i++ {
		line := lines[i]
		if providerRe.MatchString(line) {
			flush()
			cur = nil
			// Rewrite base_url in this provider section (scan ahead).
			if !reg.ExcludeLLM {
				for j := i + 1; j < len(lines) && !anySectionRe.MatchString(lines[j]); j++ {
					if bm := baseURLRe.FindStringSubmatch(lines[j]); bm != nil {
						if !strings.HasPrefix(bm[2], LLMBase) {
							lines[j] = bm[1] + "base_url = " + tomlString(LLMBase+"/v1")
							changes = append(changes, Change{"codex-provider", "llm", bm[2] + " -> " + LLMBase + "/v1"})
						}
						break
					}
				}
			}
			continue
		}
		if m := sectionRe.FindStringSubmatch(line); m != nil {
			flush()
			name := m[2]
			if name == "" {
				name = m[3]
			}
			cur = &serverState{name: name, commandIdx: -1, argsIdx: -1}
			continue
		}
		if anySectionRe.MatchString(line) {
			flush()
			continue
		}
		if cur == nil {
			continue
		}
		m := kvRe.FindStringSubmatch(line)
		if m == nil {
			continue
		}
		key, value := m[2], m[3]
		switch key {
		case "command":
			if s, err := strconv.Unquote(strings.TrimSpace(value)); err == nil {
				cur.command = s
				cur.commandIdx = i
			}
		case "args":
			cur.args = parseTOMLStringArray(value)
			cur.argsIdx = i
		case "url":
			if s, err := strconv.Unquote(strings.TrimSpace(value)); err == nil {
				switch {
				case IsOAuthRemote(nil, s):
					skipped = append(skipped, cur.name+": OAuth remote server (auth discovery breaks via gateway) — left as is")
				case isGatewayURL(s):
					skipped = append(skipped, cur.name+": already via gateway")
				default:
					reg.Remotes[cur.name] = s
					lines[i] = "url = " + tomlString(RemoteURL(cur.name))
					changes = append(changes, Change{cur.name, "remote", s + " -> " + RemoteURL(cur.name)})
				}
				cur.command = "" // remote server: nothing to wrap
			}
		}
	}
	flush()
	if len(changes) == 0 {
		return content, changes, skipped, nil
	}
	return []byte(strings.Join(lines, "\n")), changes, skipped, nil
}

func wrapArgsStrings(name string, argv []string) []string {
	return append([]string{"wrap", "--name", name, "--"}, argv...)
}

func tomlString(s string) string { return strconv.Quote(s) }

func tomlStringArray(items []string) string {
	quoted := make([]string, len(items))
	for i, item := range items {
		quoted[i] = strconv.Quote(item)
	}
	return "[" + strings.Join(quoted, ", ") + "]"
}

var tomlStringRe = regexp.MustCompile(`"((?:[^"\\]|\\.)*)"`)

func parseTOMLStringArray(value string) []string {
	var out []string
	for _, m := range tomlStringRe.FindAllStringSubmatch(value, -1) {
		if s, err := strconv.Unquote(`"` + m[1] + `"`); err == nil {
			out = append(out, s)
		}
	}
	return out
}
