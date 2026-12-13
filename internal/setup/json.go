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
		return content, nil, []string{"no mcp section"}, nil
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
			argv := stringSlice(entry["command"])
			if len(argv) == 0 || isWrapped(argv) {
				skipped = append(skipped, name+": already wrapped or no command")
				continue
			}
			entry["command"] = wrapArgv(name, argv)
			changes = append(changes, Change{name, "wrap", strings.Join(argv, " ")})
		case "remote":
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
	if len(changes) == 0 {
		return content, changes, skipped, nil
	}
	out, err := marshalJSON(root)
	return out, changes, skipped, err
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
		if url, _ := entry["url"].(string); url != "" {
			if IsOAuthRemote(entry, url) {
				skipped = append(skipped, name+": OAuth remote server (auth discovery breaks via gateway) — left as is")
				continue
			}
			if isGatewayURL(url) {
				skipped = append(skipped, name+": already via gateway")
				continue
			}
			reg.Remotes[name] = url
			entry["url"] = RemoteURL(name)
			if _, hasType := entry["type"]; !hasType {
				entry["type"] = "http"
			}
			changes = append(changes, Change{name, "remote", url + " -> " + RemoteURL(name)})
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
