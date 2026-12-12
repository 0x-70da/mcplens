//go:build !windows

package stdio

import (
	"context"
	"os/exec"
	"syscall"
)

// configureProcess puts the child in its own process group so shutdown can
// signal the whole tree (servers often spawn helpers).
func configureProcess(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
}

// killProcess kills the child's whole process group.
func killProcess(cmd *exec.Cmd) {
	if cmd.Process == nil {
		return
	}
	// Negative pid targets the process group; fall back to the child alone.
	if err := syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL); err != nil {
		_ = cmd.Process.Kill()
	}
}

// signalExitCode maps a signal death to the shell convention 128+signal.
func signalExitCode(cmd *exec.Cmd) int {
	if cmd.ProcessState == nil {
		return 0
	}
	if ws, ok := cmd.ProcessState.Sys().(syscall.WaitStatus); ok && ws.Signaled() {
		return 128 + int(ws.Signal())
	}
	return 0
}

// isBatchShim reports whether path is a Windows batch shim; never on Unix.
func isBatchShim(string) bool { return false }

// batchCommand is unreachable on Unix; see process_windows.go.
func batchCommand(ctx context.Context, path string, args []string) *exec.Cmd {
	// #nosec G204 -- argv is the operator-configured MCP server command.
	return exec.CommandContext(context.WithoutCancel(ctx), path, args...)
}
