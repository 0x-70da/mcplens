package cli

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"

	"github.com/spf13/cobra"

	"github.com/0x-70da/mcplens/internal/detect"
	"github.com/0x-70da/mcplens/internal/policy"
)

// interceptor builds the wrap policy hook. Returns nil when no policy
// and detect_mode is not block (fully transparent).
func (a *app) interceptor(server string, approved bool) func([]byte) ([]byte, bool) {
	pol, err := policy.Load(a.cfg.ConfigDir)
	if err != nil {
		a.logger.Warn("policy disabled", "error", err)
	}
	blockSecrets := a.cfg.DetectMode == "block" ||
		(pol != nil && pol.FindingAction == "block-high")
	if pol == nil && !blockSecrets {
		return nil
	}
	return func(frame []byte) ([]byte, bool) {
		var msg struct {
			ID     json.RawMessage `json:"id"`
			Method string          `json:"method"`
			Params struct {
				Name      string          `json:"name"`
				Arguments json.RawMessage `json:"arguments"`
			} `json:"params"`
		}
		if err := json.Unmarshal(frame, &msg); err != nil || msg.Method != "tools/call" {
			return nil, false
		}
		if blockSecrets {
			for _, f := range detect.Scan(frame) {
				if f.Severity == detect.High {
					return blockResponse(msg.ID, "blocked by mcplens: high-severity secret finding ("+f.RuleID+") in tool call"), true
				}
			}
		}
		if pol != nil {
			if d := pol.Decide(server, msg.Params.Name, msg.Params.Arguments, approved); !d.Allowed {
				a.logger.Warn("policy blocked tool call", "server", server, "tool", msg.Params.Name, "reason", d.Reason)
				return blockResponse(msg.ID, "blocked by mcplens policy: "+d.Reason), true
			}
		}
		return nil, false
	}
}

func blockResponse(id json.RawMessage, message string) []byte {
	if len(id) == 0 {
		id = json.RawMessage("null")
	}
	resp, _ := json.Marshal(map[string]any{
		"jsonrpc": "2.0",
		"id":      id,
		"error":   map[string]any{"code": -32001, "message": message},
	})
	return append(resp, '\n')
}

func newPolicyCmd(ctx context.Context, a *app) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "policy",
		Short: "Validate and dry-run policy.yaml",
	}
	var file string
	check := &cobra.Command{
		Use:   "check [policy.yaml]",
		Short: "Validate policy.yaml (default: config dir)",
		Args:  cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			path := file
			if len(args) == 1 {
				path = args[0]
			}
			if path == "" {
				path = filepath.Join(a.cfg.ConfigDir, "policy.yaml")
			}
			data, err := os.ReadFile(path)
			if err != nil {
				return err
			}
			pol, err := policy.Parse(data)
			if err != nil {
				return err
			}
			_, err = fmt.Fprintf(cmd.OutOrStdout(), "policy ok: %d server rule(s), finding_action=%q, tool_pinning=%q\n",
				len(pol.Servers), pol.FindingAction, pol.ToolPinning)
			return err
		},
	}
	check.Flags().StringVar(&file, "file", "", "policy file path")
	var since string
	test := &cobra.Command{
		Use:   "test",
		Short: "Dry-run policy against recorded tools/call events",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			pol, err := policy.Load(a.cfg.ConfigDir)
			if err != nil {
				return err
			}
			if pol == nil {
				return fmt.Errorf("no policy.yaml in %s", a.cfg.ConfigDir)
			}
			sinceTime, err := parseSince(since)
			if err != nil {
				return err
			}
			st, err := a.openStore(ctx)
			if err != nil {
				return err
			}
			defer func() { _ = st.Close() }()
			calls, err := st.ToolCalls(ctx, sinceTime)
			if err != nil {
				return err
			}
			blocked := 0
			out := cmd.OutOrStdout()
			for _, c := range calls {
				var params struct {
					Name      string          `json:"name"`
					Arguments json.RawMessage `json:"arguments"`
				}
				var msg struct {
					Params json.RawMessage `json:"params"`
				}
				_ = json.Unmarshal(c.Payload, &msg)
				_ = json.Unmarshal(msg.Params, &params)
				if d := pol.Decide(c.Server, params.Name, params.Arguments, false); !d.Allowed {
					blocked++
					if _, err := fmt.Fprintf(out, "would block %s %s/%s: %s\n", c.Time, c.Server, params.Name, d.Reason); err != nil {
						return err
					}
				}
			}
			_, err = fmt.Fprintf(out, "%d recorded tool calls, %d would be blocked\n", len(calls), blocked)
			return err
		},
	}
	test.Flags().StringVar(&since, "since", "", "only events newer than this (e.g. 24h, 7d)")
	cmd.AddCommand(check, test)
	return cmd
}
