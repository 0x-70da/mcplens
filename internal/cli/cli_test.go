package cli_test

import (
	"bytes"
	"context"
	"os"
	"strings"
	"testing"

	"github.com/rogpeppe/go-internal/testscript"

	"github.com/0x-70da/mcplens/internal/cli"
	"github.com/0x-70da/mcplens/internal/testutil"
)

func TestMain(m *testing.M) {
	if testutil.IsFakeMCPProcess() {
		os.Exit(testutil.RunFakeMCPFromEnv())
	}
	testscript.Main(m, map[string]func(){
		"mcplens": func() {
			os.Exit(cli.Execute(context.Background(), os.Args[1:], os.Stdout, os.Stderr,
				cli.BuildInfo{Version: "v0.0.0-test", Commit: "abc123", Date: "2026-12-12"}))
		},
	})
}

func TestCLI(t *testing.T) {
	testscript.Run(t, testscript.Params{
		Dir:                 "testdata/scripts",
		RequireExplicitExec: true,
		Setup: func(env *testscript.Env) error {
			// Isolate config/data/cache dirs inside the work dir on every OS:
			// testscript does not pass AppData/LOCALAPPDATA on Windows, and
			// scripts must never read the developer's real config.
			env.Setenv("HOME", env.WorkDir)
			env.Setenv("XDG_CONFIG_HOME", env.WorkDir)
			env.Setenv("XDG_DATA_HOME", env.WorkDir)
			env.Setenv("XDG_CACHE_HOME", env.WorkDir)
			env.Setenv("AppData", env.WorkDir)
			env.Setenv("LOCALAPPDATA", env.WorkDir)
			return nil
		},
	})
}

func TestVersionCommand(t *testing.T) {
	t.Parallel()
	var stdout, stderr bytes.Buffer
	code := cli.Execute(context.Background(), []string{"version"}, &stdout, &stderr,
		cli.BuildInfo{Version: "v1.2.3", Commit: "deadbeef", Date: "2026-12-12"})
	if code != 0 {
		t.Fatalf("exit code = %d, stderr = %s", code, stderr.String())
	}
	want := "mcplens v1.2.3 (commit deadbeef, built 2026-12-12)\n"
	if stdout.String() != want {
		t.Errorf("stdout = %q, want %q", stdout.String(), want)
	}
}

func TestInvalidLogLevelFails(t *testing.T) {
	t.Parallel()
	var stdout, stderr bytes.Buffer
	code := cli.Execute(context.Background(), []string{"--log-level=verbose", "version"}, &stdout, &stderr, cli.BuildInfo{})
	if code == 0 {
		t.Fatal("expected non-zero exit code")
	}
	if !strings.Contains(stderr.String(), "invalid log level") {
		t.Errorf("stderr = %q, want invalid log level message", stderr.String())
	}
	if stdout.Len() != 0 {
		t.Errorf("stdout must stay clean on error, got %q", stdout.String())
	}
}
