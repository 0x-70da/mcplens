package stdio

import (
	"context"
	"os/exec"
	"strconv"
	"strings"
	"syscall"
)

// configureProcess starts the child in a new process group so console
// control events can target it without killing mcplens itself.
func configureProcess(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{
		CreationFlags: syscall.CREATE_NEW_PROCESS_GROUP,
	}
}

// killProcess kills the child and its tree via taskkill, falling back to
// killing the child alone.
func killProcess(cmd *exec.Cmd) {
	if cmd.Process == nil {
		return
	}
	// #nosec G204 -- pid comes from the child we spawned.
	kill := exec.Command("taskkill", "/T", "/F", "/PID", strconv.Itoa(cmd.Process.Pid))
	if err := kill.Run(); err != nil {
		_ = cmd.Process.Kill()
	}
}

// signalExitCode has no Unix signal mapping on Windows.
func signalExitCode(*exec.Cmd) int { return 0 }

// isBatchShim reports whether path is a .cmd/.bat shim (for example npx.cmd)
// which CreateProcess cannot execute directly.
func isBatchShim(path string) bool {
	lower := strings.ToLower(path)
	return strings.HasSuffix(lower, ".cmd") || strings.HasSuffix(lower, ".bat")
}

// batchCommand runs a batch shim through cmd.exe, quoting each argument.
func batchCommand(ctx context.Context, path string, args []string) *exec.Cmd {
	quoted := make([]string, 0, len(args)+1)
	quoted = append(quoted, quoteArg(path))
	for _, arg := range args {
		quoted = append(quoted, quoteArg(arg))
	}
	// #nosec G204 -- argv is the operator-configured MCP server command.
	cmd := exec.CommandContext(context.WithoutCancel(ctx), "cmd.exe")
	cmd.SysProcAttr = &syscall.SysProcAttr{
		// /s /c with the whole command wrapped in one extra pair of
		// quotes: without it, cmd.exe strips the first and last quote
		// of a quoted shim path (e.g. "C:\Program Files\nodejs\npx.cmd")
		// and drops into an interactive prompt instead of running it.
		CmdLine:       `/s /c "` + strings.Join(quoted, " ") + `"`,
		CreationFlags: syscall.CREATE_NEW_PROCESS_GROUP,
	}
	return cmd
}

// quoteArg quotes one argument for cmd.exe when it contains spaces, quotes
// or cmd metacharacters, escaping embedded quotes by doubling them.
func quoteArg(arg string) string {
	if arg != "" && !strings.ContainsAny(arg, " \t\"&|<>^%()") {
		return arg
	}
	return `"` + strings.ReplaceAll(arg, `"`, `""`) + `"`
}
