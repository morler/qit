package config

import (
	"os"
	"testing"

	"github.com/morler/qit/internal/testenv"
)

func TestMain(m *testing.M) {
	os.Exit(testenv.Run(m))
}
