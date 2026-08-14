// Command rex is a config- and plugin-driven coding agent CLI.
package main

import (
	"os"
	"runtime/debug"

	"rex/internal/cli"
	"rex/internal/config"
	"rex/internal/crashreport"

	// Blank imports wire compile-time built-ins into their registries.
	_ "rex/internal/provider/anthropic"
	_ "rex/internal/provider/openai"
	_ "rex/internal/provider/responses"
	_ "rex/internal/tool/builtin"
)

// version is injected at build time via -ldflags "-X main.version=...".
var version = "dev"

var runCLI = cli.Run

func main() {
	os.Exit(runWithCrashCapture(os.Args[1:], version))
}

func runWithCrashCapture(args []string, buildVersion string) (exitCode int) {
	defer func() {
		if recovered := recover(); recovered != nil {
			_ = crashreport.CapturePanic(config.RexHomeDir(), buildVersion, recovered, debug.Stack())
			panic(recovered)
		}
	}()
	return runCLI(args, buildVersion)
}
