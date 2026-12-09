// Command webtopui-agent runs on a Docker host and joins it to a webtopUI
// manager (ADR 0024). Configure it with WEBTOPUI_AGENT_* variables; see
// docs/configuration.md.
package main

import (
	"os"

	"webtopui/internal/agent"
)

var version = "dev"

func main() { os.Exit(agent.Main(version, os.Args[1:])) }
