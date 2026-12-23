package agent

import (
	"os"
	"testing"

	"github.com/paul-nameless/qit/internal/testenv"
	"github.com/paul-nameless/qit/internal/tools/lsptest"
)

func TestMain(m *testing.M) {
	if os.Getenv(lsptest.Env) == "1" {
		lsptest.Serve()
		os.Exit(0)
	}
	os.Exit(testenv.Run(m))
}
