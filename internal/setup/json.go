package setup

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strings"
)

type jsonStyle int

const (
	jsonStyleClaude jsonStyle = iota
	jsonStyleCopilot
)

// rewriteOpenCode handles opencode.json: mcp.<name> with type local
// (command array) or remote (url). Also tolerates mcp.servers nesting.
func rewriteOpenCode(content []byte, reg *Registry) ([]byte, []Change, []string, error) {
	root, err := parseJSONObject(content)
	if err != nil {
		return nil, nil, nil, err
	}
	mcp, _ := root["mcp"].(map[string]any)
	if mcp == nil {
		mcp = map[string]any{}
	}
	servers := mcp
	if nested, ok := mcp["servers"].(map[string]any); ok {
		servers = nested
	}
	var changes []Change
	var skipped []string
	for _, name := range sortedKeys(servers) {
		entry, ok := servers[name].(map[string]any)
		if !ok {
			skipped = append(skipped, name+": not an object")
			continue
		}
		switch entry["type"] {
		case "local":
			if reg.ExcludeWrap {
				skipped = append(skipped, name+": wrap excluded")
				continue
			}
			argv := stringSlice(entry["command"])
			if len(argv) == 0 || isWrapped(argv) {
				skipped = append(skipped, name+": already wrapped or no command")
				continue
			}
			entry["command"] = wrapArgv(name, argv)
			changes = append(changes, Change{name, "wrap", strings.Join(argv, " ")})
		case "remote":
			if reg.ExcludeRemote {
				skipped = append(skipped, name+": remote excluded")
				continue
			}
			url, _ := entry["url"].(string)
			if IsOAuthRemote(entry, url) {
				skipped = append(skipped, name+": OAuth remote server (auth discovery breaks via gateway) — left as is")
				continue
			}
			if url == "" || isGatewayURL(url) {
				skipped = append(skipped, name+": already via gateway or no url")
				continue
			}
			reg.Remotes[name] = url
			entry["url"] = RemoteURL(name)
			changes = append(changes, Change{name, "remote", url + " -> " + RemoteURL(name)})
		default:
			skipped = append(skipped, name+": unknown type")
		}
	}
	if !reg.ExcludeLLM {
		lc, ls := rewriteOpenCodeProviders(root)
		changes = append(changes, lc...)
		skipped = append(skipped, ls...)
	}
	if len(changes) == 0 {
		return content, changes, skipped, nil
	}
	out, err := marshalJSON(root)
	return out, changes, skipped, err
}

// rewriteOpenCodeProviders routes known providers (anthropic/openai)
// through the mcplens LLM proxy by setting options.baseURL, only when the
// provider entry exists and has no baseURL yet (never overrides a custom
// endpoint, never touches API keys).
func rewriteOpenCodeProviders(root map[string]any) ([]Change, []string) {
	providers, _ := root["provider"].(map[string]any)
	if providers == nil {
		// No provider section: if the configured model is an OpenCode
		// Zen model (e.g. opencode/big-pickle), create just that entry.
		if model, _ := root["model"].(string); strings.HasPrefix(model, "opencode/") {
			providers = map[string]any{"opencode": map[string]any{}}
			root["provider"] = providers
		} else {
			return nil, []string{"llm: no provider section and no opencode/* model (model routing left as is; set provider baseURL manually)"}
		}
	}
	var changes []Change
	var skipped []string
	for _, name := range []string{"anthropic", "openai", "opencode", "openrouter"} {
		entry, ok := providers[name].(map[string]any)
		if !ok {
			continue
		}
		options, _ := entry["options"].(map[string]any)
		if options == nil {
			options = map[string]any{}
			entry["options"] = options
		}
		if existing, _ := options["baseURL"].(string); existing != "" {
			if strings.HasPrefix(existing, LLMBase) {
				skipped = append(skipped, "llm "+name+": already via mcplens")
			} else {
				skipped = append(skipped, "llm "+name+": custom baseURL left as is")
			}
			continue
		}
		target := LLMBase + "/v1"
		if name == "opencode" {
			target = LLMBase + "/zen/v1"
		}
		if name == "openrouter" {
			target = LLMBase + "/openrouter/v1"
		}
		options["baseURL"] = target
		changes = append(changes, Change{name, "llm", "baseURL -> " + target})
	}
	return changes, skipped
}

// rewriteJSONServers handles mcpServers/servers maps where a local server
// is {command, args} and a remote is {type: http, url}.
func rewriteJSONServers(content []byte, reg *Registry, key string, _ jsonStyle) ([]byte, []Change, []string, error) {
	root, err := parseJSONObject(content)
	if err != nil {
		return nil, nil, nil, err
	}
	servers, _ := root[key].(map[string]any)
	if servers == nil {
		return content, nil, []string{"no " + key + " section"}, nil
	}
	var changes []Change
	var skipped []string
	for _, name := range sortedKeys(servers) {
		entry, ok := servers[name].(map[string]any)
		if !ok {
			skipped = append(skipped, name+": not an object")
			continue
		}
		urlKey := "url"
		if _, ok := entry["serverUrl"]; ok {
			urlKey = "serverUrl"
		}
		if url, _ := entry[urlKey].(string); url != "" {
			if reg.ExcludeRemote {
				skipped = append(skipped, name+": remote excluded")
				continue
			}
			if IsOAuthRemote(entry, url) {
				skipped = append(skipped, name+": OAuth remote server (auth discovery breaks via gateway) — left as is")
				continue
			}
			if isGatewayURL(url) {
				skipped = append(skipped, name+": already via gateway")
				continue
			}
			reg.Remotes[name] = url
			entry[urlKey] = RemoteURL(name)
			if _, hasType := entry["type"]; !hasType {
				entry["type"] = "http"
			}
			changes = append(changes, Change{name, "remote", url + " -> " + RemoteURL(name)})
			continue
		}
		if reg.ExcludeWrap {
			skipped = append(skipped, name+": wrap excluded")
			continue
		}
		command, _ := entry["command"].(string)
		if command == "" || isWrapped([]string{command}) {
			skipped = append(skipped, name+": already wrapped or no command")
			continue
		}
		args := stringSlice(entry["args"])
		entry["command"] = "mcplens"
		entry["args"] = wrapArgs(name, append([]string{command}, args...))
		changes = append(changes, Change{name, "wrap", command + " " + strings.Join(args, " ")})
	}
	if len(changes) == 0 {
		return content, changes, skipped, nil
	}
	out, err := marshalJSON(root)
	return out, changes, skipped, err
}

func wrapArgv(name string, argv []string) []any {
	out := []any{"mcplens", "wrap", "--name", name, "--"}
	for _, a := range argv {
		out = append(out, a)
	}
	return out
}

func wrapArgs(name string, argv []string) []any {
	out := []any{"wrap", "--name", name, "--"}
	for _, a := range argv {
		out = append(out, a)
	}
	return out
}

func parseJSONObject(content []byte) (map[string]any, error) {
	dec := json.NewDecoder(bytes.NewReader(content))
	dec.UseNumber()
	var root map[string]any
	if err := dec.Decode(&root); err != nil {
		return nil, fmt.Errorf("parse JSON: %w", err)
	}
	return root, nil
}

func marshalJSON(root map[string]any) ([]byte, error) {
	out, err := json.MarshalIndent(root, "", "  ")
	if err != nil {
		return nil, err
	}
	return append(out, '\n'), nil
}

func stringSlice(v any) []string {
	arr, _ := v.([]any)
	out := make([]string, 0, len(arr))
	for _, item := range arr {
		if s, ok := item.(string); ok {
			out = append(out, s)
		}
	}
	return out
}

// rewriteClaudeSettings routes Claude Code model traffic via the LLM
// proxy by setting env.ANTHROPIC_BASE_URL in ~/.claude/settings.json,
// only when absent (never overrides a custom endpoint).
func rewriteClaudeSettings(content []byte, reg *Registry) ([]byte, []Change, []string, error) {
	if reg.ExcludeLLM {
		return content, nil, []string{"llm excluded"}, nil
	}
	root, err := parseJSONObject(content)
	if err != nil {
		return nil, nil, nil, err
	}
	env, _ := root["env"].(map[string]any)
	if env == nil {
		env = map[string]any{}
		root["env"] = env
	}
	if existing, _ := env["ANTHROPIC_BASE_URL"].(string); existing != "" {
		return content, nil, []string{"llm claude: ANTHROPIC_BASE_URL already set, left as is"}, nil
	}
	env["ANTHROPIC_BASE_URL"] = LLMBase
	out, err := marshalJSON(root)
	return out, []Change{{"claude", "llm", "ANTHROPIC_BASE_URL -> " + LLMBase}}, nil, err
}
