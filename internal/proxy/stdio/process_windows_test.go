//go:build windows

package stdio

import (
	"context"
	"strings"
	"testing"
)

// Regression: npx.cmd under "C:\Program Files" must run through
// cmd.exe /s /c with an outer quote pair, otherwise cmd strips quotes
// and opens an interactive prompt (wrap hangs, client times out).
func TestBatchCommandQuoting(t *testing.T) {
	cmd := batchCommand(context.Background(),
		`C:\Program Files\nodejs\npx.cmd`,
		[]string{"-y", "@modelcontextprotocol/server-filesystem", `E:\Workspace\ezform`})
	want := `/s /c ""C:\Program Files\nodejs\npx.cmd" -y @modelcontextprotocol/server-filesystem E:\Workspace\ezform"`
	if cmd.SysProcAttr.CmdLine != want {
		t.Errorf("CmdLine = %q, want %q", cmd.SysProcAttr.CmdLine, want)
	}
}

func TestQuoteArg(t *testing.T) {
	cases := map[string]string{
		"-y":            "-y",
		`E:\a b\c`:      `"E:\a b\c"`,
		"a&b":           `"a&b"`,
		`say "hi"`:      `"say ""hi"""`,
		"":              `""`,
		"plain-path_1.": "plain-path_1.",
	}
	for in, want := range cases {
		if got := quoteArg(in); got != want {
			t.Errorf("quoteArg(%q) = %q, want %q", in, got, want)
		}
	}
	if !strings.HasSuffix(strings.ToLower("NPX.CMD"), ".cmd") || !isBatchShim(`C:\x\npx.cmd`) {
		t.Error("isBatchShim should match .cmd")
	}
}
