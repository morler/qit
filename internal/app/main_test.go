package app

import (
	"os"
	"testing"

	"github.com/paul-nameless/qit/internal/mcp/mcptest"
	"github.com/paul-nameless/qit/internal/testenv"
)

func TestMain(m *testing.M) {
	if len(os.Args) > 1 && os.Args[1] == "subagent-test-child" {
		os.Exit(Main(os.Args[2:], ""))
	}
	if os.Getenv(mcptest.Env) == "1" {
		mcptest.Serve(os.Stdin, os.Stdout)
		return
	}
	os.Exit(testenv.Run(m))
}
