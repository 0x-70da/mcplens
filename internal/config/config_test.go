package config

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/google/go-cmp/cmp"
	"github.com/spf13/pflag"
)

func testPaths(t *testing.T) Paths {
	t.Helper()
	dir := t.TempDir()
	return Paths{
		DataDir:   filepath.Join(dir, "data"),
		ConfigDir: filepath.Join(dir, "config"),
		CacheDir:  filepath.Join(dir, "cache"),
	}
}

func noEnv(string) string { return "" }

func TestLoadDefaults(t *testing.T) {
	t.Parallel()
	paths := testPaths(t)
	cfg, err := load(paths, "", nil, noEnv)
	if err != nil {
		t.Fatal(err)
	}
	want := Config{
		Log:       LogConfig{Level: "info", Format: "text"},
		DataDir:   paths.DataDir,
		ConfigDir: paths.ConfigDir,
		CacheDir:  paths.CacheDir,
	}
	if diff := cmp.Diff(want, cfg); diff != "" {
		t.Errorf("config mismatch (-want +got):\n%s", diff)
	}
}

func TestLoadPrecedence(t *testing.T) {
	t.Parallel()
	paths := testPaths(t)
	if err := os.MkdirAll(paths.ConfigDir, 0o700); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(paths.ConfigDir, "config.yaml")
	content := "log:\n  level: warn\n  format: json\ndata_dir: /from/file\n"
	if err := os.WriteFile(file, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}

	env := func(key string) string {
		if key == "MCPLENS_LOG_LEVEL" {
			return "error"
		}
		return ""
	}
	flags := pflag.NewFlagSet("test", pflag.ContinueOnError)
	flags.String("config", "", "")
	flags.String("log-level", "info", "")
	flags.String("log-format", "text", "")
	flags.String("data-dir", "", "")
	if err := flags.Parse([]string{"--log-format=text"}); err != nil {
		t.Fatal(err)
	}

	cfg, err := load(paths, "", flags, env)
	if err != nil {
		t.Fatal(err)
	}
	// flag (text) beats file (json); env (error) beats file (warn);
	// file data_dir beats the default.
	want := Config{
		Log:        LogConfig{Level: "error", Format: "text"},
		DataDir:    "/from/file",
		ConfigDir:  paths.ConfigDir,
		CacheDir:   paths.CacheDir,
		ConfigFile: file,
	}
	if diff := cmp.Diff(want, cfg); diff != "" {
		t.Errorf("config mismatch (-want +got):\n%s", diff)
	}
}

func TestLoadExplicitConfigFileMissing(t *testing.T) {
	t.Parallel()
	_, err := load(testPaths(t), filepath.Join(t.TempDir(), "nope.yaml"), nil, noEnv)
	if err == nil {
		t.Fatal("expected error for missing explicit config file")
	}
}

func TestLoadInvalidValues(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name string
		env  map[string]string
	}{
		{"bad level", map[string]string{"MCPLENS_LOG_LEVEL": "verbose"}},
		{"bad format", map[string]string{"MCPLENS_LOG_FORMAT": "xml"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			getenv := func(key string) string { return tt.env[key] }
			if _, err := load(testPaths(t), "", nil, getenv); err == nil {
				t.Fatal("expected validation error")
			}
		})
	}
}

func TestPathsFor(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name       string
		goos       string
		env        map[string]string
		wantDataIn string
	}{
		{"linux xdg", "linux", map[string]string{"XDG_DATA_HOME": "/xdg/data"}, filepath.Join("/xdg/data", "mcplens")},
		{"linux default", "linux", nil, filepath.Join("/home/u", ".local", "share", "mcplens")},
		{"darwin", "darwin", nil, filepath.Join("/cfg", "mcplens")},
		{"windows localappdata", "windows", map[string]string{"LOCALAPPDATA": `C:\Users\u\AppData\Local`}, filepath.Join(`C:\Users\u\AppData\Local`, "mcplens")},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			getenv := func(key string) string { return tt.env[key] }
			got := pathsFor(tt.goos, "/home/u", "/cfg", "/cache", getenv)
			if got.DataDir != tt.wantDataIn {
				t.Errorf("DataDir = %q, want %q", got.DataDir, tt.wantDataIn)
			}
			if got.ConfigDir != filepath.Join("/cfg", "mcplens") {
				t.Errorf("ConfigDir = %q", got.ConfigDir)
			}
			if got.CacheDir != filepath.Join("/cache", "mcplens") {
				t.Errorf("CacheDir = %q", got.CacheDir)
			}
		})
	}
}
