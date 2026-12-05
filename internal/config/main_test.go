package config

import (
	"os"
	"testing"

	"github.com/paul-nameless/qit/internal/testenv"
)

func TestMain(m *testing.M) {
	os.Exit(testenv.Run(m))
}
