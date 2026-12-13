package setup_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/0x-70da/mcplens/internal/setup"
)

func clientByName(t *testing.T, name string) setup.Client {
	t.Helper()
	for _, c := range setup.Clients() {
		if c.Name == name {
			return c
		}
	}
	t.Fatalf("no client %s", name)
	return setup.Client{}
}

func writeFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestSetupOpenCodeClaudeCopilotCodex(t *testing.T) {
	home := t.TempDir()
	cwd := t.TempDir()
	writeFile(t, filepath.Join(cwd, "opencode.json"), `{
  "mcp": {
    "filesystem": {"type": "local", "command": ["npx", "-y", "server-filesystem", "/tmp"], "enabled": true},
    "context7": {"type": "remote", "url": "https://mcp.context7.com/mcp", "enabled": true}
  }
}`)
	writeFile(t, filepath.Join(home, ".claude.json"), `{
  "mcpServers": {
    "github": {"type": "http", "url": "https://api.githubcopilot.com/mcp/"},
    "local": {"command": "node", "args": ["server.js"]}
  }
}`)
	writeFile(t, filepath.Join(home, ".copilot", "mcp-config.json"), `{
  "mcpServers": {"docs": {"type": "http", "url": "https://example.com/mcp"}}
}`)
	writeFile(t, filepath.Join(home, ".codex", "config.toml"), `model = "gpt-x"

[mcp_servers.context7]
command = "npx"
args = ["-y", "@upstash/context7-mcp"]

[mcp_servers.figma]
url = "https://mcp.figma.com/mcp"
`)
	reg := &setup.Registry{Path: filepath.Join(t.TempDir(), "remotes.json"), Remotes: map[string]string{}}
	for _, name := range []string{"opencode", "claude", "copilot", "codex"} {
		results, err := setup.Apply(clientByName(t, name), home, cwd, reg, false)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		total := 0
		for _, r := range results {
			total += len(r.Changes)
		}
		if total == 0 {
			t.Errorf("%s: no changes", name)
		}
		// Idempotent: second apply changes nothing.
		results, err = setup.Apply(clientByName(t, name), home, cwd, reg, false)
		if err != nil {
			t.Fatal(err)
		}
		for _, r := range results {
			if len(r.Changes) != 0 {
				t.Errorf("%s second apply changed: %+v", name, r.Changes)
			}
		}
	}
	if reg.Remotes["context7"] != "https://mcp.context7.com/mcp" {
		t.Errorf("remotes = %+v", reg.Remotes)
	}
	// OAuth remotes (github, figma) are skipped, never registered.
	if _, ok := reg.Remotes["github"]; ok {
		t.Errorf("github OAuth remote should be skipped: %+v", reg.Remotes)
	}
	if _, ok := reg.Remotes["figma"]; ok {
		t.Errorf("remotes = %+v", reg.Remotes)
	}
	oc, _ := os.ReadFile(filepath.Join(cwd, "opencode.json"))
	if !strings.Contains(string(oc), `"mcplens"`) || !strings.Contains(string(oc), "127.0.0.1:7778/mcp/context7") {
		t.Errorf("opencode.json = %s", oc)
	}
	codex, _ := os.ReadFile(filepath.Join(home, ".codex", "config.toml"))
	if !strings.Contains(string(codex), `command = "mcplens"`) ||
		!strings.Contains(string(codex), "https://mcp.figma.com/mcp") ||
		!strings.Contains(string(codex), `model = "gpt-x"`) {
		t.Errorf("config.toml = %s", codex)
	}
	// Undo restores.
	if _, err := setup.Undo(clientByName(t, "opencode"), home, cwd); err != nil {
		t.Fatal(err)
	}
	oc, _ = os.ReadFile(filepath.Join(cwd, "opencode.json"))
	if strings.Contains(string(oc), "127.0.0.1") {
		t.Errorf("undo failed: %s", oc)
	}
}
