// Package setup rewrites MCP client configurations so traffic flows
// through mcplens automatically: local servers get wrapped, remote
// servers point at the mcplens gateway (which remembers the real
// upstream). Every rewrite keeps a backup and can be undone.
package setup

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// ProxyBase is where the gateway listens (mcplens up / proxy).
const ProxyBase = "http://127.0.0.1:7778"

// RemoteURL is the gateway URL for one remote server.
func RemoteURL(name string) string { return ProxyBase + "/mcp/" + name }

// Registry remembers real upstream URLs for remote servers, in
// <config dir>/remotes.json.
type Registry struct {
	Path    string            `json:"-"`
	Remotes map[string]string `json:"remotes"`
	// Exclusions for this run (not persisted).
	ExcludeLLM    bool `json:"-"`
	ExcludeWrap   bool `json:"-"`
	ExcludeRemote bool `json:"-"`
}

// LLMBase is where the LLM proxy listens (mcplens up / llm).
const LLMBase = "http://127.0.0.1:7779"

// LoadRegistry reads the registry (empty when absent).
func LoadRegistry(configDir string) (*Registry, error) {
	r := &Registry{
		Path:    filepath.Join(configDir, "remotes.json"),
		Remotes: map[string]string{},
	}
	data, err := os.ReadFile(r.Path)
	if os.IsNotExist(err) {
		return r, nil
	}
	if err != nil {
		return nil, err
	}
	if err := json.Unmarshal(data, r); err != nil {
		return nil, fmt.Errorf("parse %s: %w", r.Path, err)
	}
	if r.Remotes == nil {
		r.Remotes = map[string]string{}
	}
	return r, nil
}

// Save writes the registry atomically-ish with private permissions.
func (r *Registry) Save() error {
	if err := os.MkdirAll(filepath.Dir(r.Path), 0o700); err != nil {
		return err
	}
	data, err := json.MarshalIndent(r, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(r.Path, append(data, '\n'), 0o600)
}

// Change describes one server rewrite.
type Change struct {
	Server string
	Kind   string // "wrap" or "remote"
	Detail string
}

// Result is the outcome for one client config file.
type Result struct {
	Client  string
	Path    string `json:"-"`
	Changes []Change
	Skipped []string
}

// Client is one supported MCP client adapter.
type Client struct {
	Name string
	// Paths returns candidate config files (first existing wins, unless
	// all=true for clients with several live files).
	Paths func(home, cwd string) []string
	All   bool
	// Rewrite transforms file content, registering remotes. It returns
	// the new content and what changed. Idempotent.
	Rewrite func(content []byte, reg *Registry) ([]byte, []Change, []string, error)
}

// Clients returns all supported adapters.
func Clients() []Client {
	return []Client{
		{
			Name: "opencode",
			Paths: func(home, cwd string) []string {
				return []string{
					filepath.Join(cwd, "opencode.json"),
					filepath.Join(home, ".config", "opencode", "opencode.json"),
				}
			},
			Rewrite: rewriteOpenCode,
		},
		{
			Name: "claude",
			Paths: func(home, cwd string) []string {
				return []string{
					filepath.Join(cwd, ".mcp.json"),
					filepath.Join(home, ".claude.json"),
				}
			},
			All: true,
			Rewrite: func(content []byte, reg *Registry) ([]byte, []Change, []string, error) {
				return rewriteJSONServers(content, reg, "mcpServers", jsonStyleClaude)
			},
		},
		{
			Name: "claude-settings",
			Paths: func(home, _ string) []string {
				return []string{filepath.Join(home, ".claude", "settings.json")}
			},
			Rewrite: rewriteClaudeSettings,
		},
		{
			Name: "claude-desktop",
			Paths: func(home, _ string) []string {
				paths := []string{
					filepath.Join(home, "Library", "Application Support", "Claude", "claude_desktop_config.json"),
					filepath.Join(home, ".config", "Claude", "claude_desktop_config.json"),
				}
				if appData := os.Getenv("APPDATA"); appData != "" {
					paths = append([]string{filepath.Join(appData, "Claude", "claude_desktop_config.json")}, paths...)
				}
				return paths
			},
			Rewrite: func(content []byte, reg *Registry) ([]byte, []Change, []string, error) {
				return rewriteJSONServers(content, reg, "mcpServers", jsonStyleClaude)
			},
		},
		{
			Name: "cursor",
			Paths: func(home, cwd string) []string {
				return []string{
					filepath.Join(cwd, ".cursor", "mcp.json"),
					filepath.Join(home, ".cursor", "mcp.json"),
				}
			},
			All: true,
			Rewrite: func(content []byte, reg *Registry) ([]byte, []Change, []string, error) {
				return rewriteJSONServers(content, reg, "mcpServers", jsonStyleClaude)
			},
		},
		{
			Name: "vscode",
			Paths: func(home, cwd string) []string {
				paths := []string{filepath.Join(cwd, ".vscode", "mcp.json")}
				if appData := os.Getenv("APPDATA"); appData != "" {
					paths = append(paths, filepath.Join(appData, "Code", "User", "mcp.json"))
				}
				paths = append(paths,
					filepath.Join(home, "Library", "Application Support", "Code", "User", "mcp.json"),
					filepath.Join(home, ".config", "Code", "User", "mcp.json"),
				)
				return paths
			},
			All: true,
			Rewrite: func(content []byte, reg *Registry) ([]byte, []Change, []string, error) {
				return rewriteJSONServers(content, reg, "servers", jsonStyleCopilot)
			},
		},
		{
			Name: "antigravity",
			Paths: func(home, cwd string) []string {
				return []string{
					filepath.Join(cwd, ".agents", "mcp_config.json"),
					filepath.Join(home, ".gemini", "config", "mcp_config.json"),
				}
			},
			All: true,
			Rewrite: func(content []byte, reg *Registry) ([]byte, []Change, []string, error) {
				return rewriteJSONServers(content, reg, "mcpServers", jsonStyleClaude)
			},
		},
		{
			Name: "codex",
			Paths: func(home, cwd string) []string {
				return []string{
					filepath.Join(cwd, ".codex", "config.toml"),
					filepath.Join(home, ".codex", "config.toml"),
				}
			},
			All:     true,
			Rewrite: rewriteCodex,
		},
		{
			Name: "copilot",
			Paths: func(home, cwd string) []string {
				copilotHome := os.Getenv("COPILOT_HOME")
				if copilotHome == "" {
					copilotHome = filepath.Join(home, ".copilot")
				}
				return []string{
					filepath.Join(copilotHome, "mcp-config.json"),
					filepath.Join(cwd, ".vscode", "mcp.json"),
				}
			},
			All: true,
			Rewrite: func(content []byte, reg *Registry) ([]byte, []Change, []string, error) {
				// Portable format uses mcpServers; VS Code editor format
				// uses servers. Detect by content.
				key := "mcpServers"
				if !strings.Contains(string(content), `"mcpServers"`) {
					key = "servers"
				}
				return rewriteJSONServers(content, reg, key, jsonStyleCopilot)
			},
		},
	}
}

// Apply rewrites one client's config file(s). With dryRun it only reports.
func Apply(client Client, home, cwd string, reg *Registry, dryRun bool) ([]Result, error) {
	var results []Result
	for _, path := range client.Paths(home, cwd) {
		content, err := os.ReadFile(path)
		if os.IsNotExist(err) {
			continue
		}
		if err != nil {
			return results, err
		}
		newContent, changes, skipped, err := client.Rewrite(content, reg)
		if err != nil {
			return results, fmt.Errorf("%s %s: %w", client.Name, path, err)
		}
		res := Result{Client: client.Name, Path: path, Changes: changes, Skipped: skipped}
		results = append(results, res)
		if len(changes) > 0 && !dryRun {
			if err := writeWithBackup(path, content, newContent); err != nil {
				return results, err
			}
		}
		if !client.All {
			break
		}
	}
	return results, nil
}

// Undo restores backups for one client.
func Undo(client Client, home, cwd string) ([]string, error) {
	var restored []string
	for _, path := range client.Paths(home, cwd) {
		backup := path + ".mcplens-backup"
		data, err := os.ReadFile(backup)
		if os.IsNotExist(err) {
			continue
		}
		if err != nil {
			return restored, err
		}
		if err := os.WriteFile(path, data, 0o600); err != nil { //nolint:gosec // path is the client config the user asked setup to restore
			return restored, err
		}
		_ = os.Remove(backup)
		restored = append(restored, path)
		if !client.All {
			break
		}
	}
	return restored, nil
}

func writeWithBackup(path string, original, updated []byte) error {
	backup := path + ".mcplens-backup"
	if _, err := os.Stat(backup); os.IsNotExist(err) {
		//nolint:gosec // backup beside the client config setup rewrites
		if err := os.WriteFile(backup, original, 0o600); err != nil {
			return err
		}
	}
	info, err := os.Stat(path)
	perm := os.FileMode(0o600)
	if err == nil {
		perm = info.Mode().Perm()
	}
	return os.WriteFile(path, updated, perm) //nolint:gosec // path is the client config the user asked setup to rewrite
}

// sortedKeys for deterministic change lists.
func sortedKeys[V any](m map[string]V) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

// isWrapped reports whether a command already runs through mcplens.
func isWrapped(argv []string) bool {
	return len(argv) >= 2 && filepath.Base(argv[0]) == "mcplens" ||
		len(argv) >= 1 && strings.HasPrefix(filepath.Base(argv[0]), "mcplens")
}

// isGatewayURL reports whether url already points at the mcplens gateway.
func isGatewayURL(url string) bool {
	return strings.HasPrefix(url, ProxyBase+"/mcp/")
}

// oauthHosts are remote MCP hosts known to use OAuth discovery from the
// server URL; rewriting them to 127.0.0.1 breaks their login flow, so
// setup skips them.
var oauthHosts = []string{
	"api.githubcopilot.com",
	"mcp.notion.com",
	"mcp.figma.com",
	"mcp.linear.app",
	"mcp.atlassian.com",
	"mcp.sentry.dev",
}

// IsOAuthRemote reports whether a remote entry likely uses OAuth.
func IsOAuthRemote(entry map[string]any, rawURL string) bool {
	if entry != nil {
		if _, ok := entry["oauth"]; ok {
			return true
		}
		if _, ok := entry["oauthClientId"]; ok {
			return true
		}
	}
	for _, host := range oauthHosts {
		if strings.Contains(rawURL, host) {
			return true
		}
	}
	return false
}
