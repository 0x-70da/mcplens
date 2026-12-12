// Command mcplens is a local-first MCP gateway and AI traffic inspector.
package main

import (
	"os"

	"github.com/0x-70da/mcplens/internal/cli"
)

// Version metadata, injected via ldflags by GoReleaser at release time.
var (
	version string
	commit  string
	date    string
)

func main() {
	os.Exit(cli.Main(cli.BuildInfo{Version: version, Commit: commit, Date: date}))
}
