package cli

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"

	"github.com/spf13/cobra"
)

// autostart installs `mcplens up` to run at login so the gateway is
// always listening and users never hit "remote server won't connect"
// because they forgot to start it.
func newAutostartCmd(ctx context.Context, a *app) *cobra.Command {
	var (
		remove bool
		status bool
	)
	cmd := &cobra.Command{
		Use:   "autostart",
		Short: "Run mcplens up automatically at login",
		Long: `autostart registers "mcplens up" with your OS (Windows Task
Scheduler, macOS LaunchAgent, Linux systemd user unit) so the gateway
is always running after setup. --remove unregisters it, --status shows
whether it is registered.`,
		Args: cobra.NoArgs,
		RunE: func(_ *cobra.Command, _ []string) error {
			exe, err := os.Executable()
			if err != nil {
				return err
			}
			if abs, err := filepath.Abs(exe); err == nil {
				exe = abs
			}
			switch {
			case status:
				installed, detail := autostartStatus(ctx)
				_, err := fmt.Fprintf(a.stdout, "autostart: %v (%s)\n", installed, detail)
				return err
			case remove:
				if err := autostartRemove(ctx); err != nil {
					return err
				}
				_, err := fmt.Fprintln(a.stdout, "autostart removed.")
				return err
			default:
				if err := autostartInstall(ctx, exe); err != nil {
					return err
				}
				_, err := fmt.Fprintf(a.stdout,
					"autostart installed: %s up will run at login.\n", exe)
				return err
			}
		},
	}
	flags := cmd.Flags()
	flags.BoolVar(&remove, "remove", false, "unregister autostart")
	flags.BoolVar(&status, "status", false, "show autostart registration")
	return cmd
}

const autostartName = "mcplens-up"

func runCmd(ctx context.Context, name string, args ...string) error {
	// #nosec G204 -- fixed OS registration commands, exe path is our own binary.
	cmd := exec.CommandContext(ctx, name, args...)
	out, err := cmd.CombinedOutput()
	if err != nil {
		return fmt.Errorf("%s %v: %w: %s", name, args, err, out)
	}
	return nil
}

func autostartInstall(ctx context.Context, exe string) error {
	switch runtime.GOOS {
	case "windows":
		return runCmd(ctx, "schtasks", "/Create", "/TN", autostartName,
			"/TR", fmt.Sprintf(`"%s" up --permanent`, exe), "/SC", "ONLOGON", "/F")
	case "darwin":
		plist := launchAgentPath()
		if err := os.MkdirAll(filepath.Dir(plist), 0o750); err != nil {
			return err
		}
		content := fmt.Sprintf(`<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0"><dict>
<key>Label</key><string>dev.mcplens.up</string>
<key>ProgramArguments</key><array><string>%s</string><string>up</string><string>--permanent</string></array>
<key>RunAtLoad</key><true/><key>KeepAlive</key><true/>
</dict></plist>
`, exe)
		if err := os.WriteFile(plist, []byte(content), 0o600); err != nil {
			return err
		}
		return runCmd(ctx, "launchctl", "load", plist)
	default: // linux systemd user unit
		unit := systemdUnitPath()
		if err := os.MkdirAll(filepath.Dir(unit), 0o750); err != nil {
			return err
		}
		content := fmt.Sprintf(`[Unit]
Description=mcplens gateway (dashboard + MCP proxy + LLM proxy)
After=network.target

[Service]
ExecStart=%s up --permanent
Restart=on-failure

[Install]
WantedBy=default.target
`, exe)
		if err := os.WriteFile(unit, []byte(content), 0o600); err != nil {
			return err
		}
		if err := runCmd(ctx, "systemctl", "--user", "daemon-reload"); err != nil {
			return err
		}
		return runCmd(ctx, "systemctl", "--user", "enable", "--now", autostartName+".service")
	}
}

func autostartRemove(ctx context.Context) error {
	switch runtime.GOOS {
	case "windows":
		return runCmd(ctx, "schtasks", "/Delete", "/TN", autostartName, "/F")
	case "darwin":
		plist := launchAgentPath()
		_ = runCmd(ctx, "launchctl", "unload", plist)
		return os.Remove(plist)
	default:
		_ = runCmd(ctx, "systemctl", "--user", "disable", "--now", autostartName+".service")
		return os.Remove(systemdUnitPath())
	}
}

func autostartStatus(ctx context.Context) (bool, string) {
	switch runtime.GOOS {
	case "windows":
		err := runCmd(ctx, "schtasks", "/Query", "/TN", autostartName)
		return err == nil, "Windows Task Scheduler " + autostartName
	case "darwin":
		_, err := os.Stat(launchAgentPath())
		return err == nil, launchAgentPath()
	default:
		_, err := os.Stat(systemdUnitPath())
		return err == nil, systemdUnitPath()
	}
}

func launchAgentPath() string {
	home, _ := os.UserHomeDir()
	return filepath.Join(home, "Library", "LaunchAgents", "dev.mcplens.up.plist")
}

func systemdUnitPath() string {
	home, _ := os.UserHomeDir()
	configHome := os.Getenv("XDG_CONFIG_HOME")
	if configHome == "" {
		configHome = filepath.Join(home, ".config")
	}
	return filepath.Join(configHome, "systemd", "user", autostartName+".service")
}
