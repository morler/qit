package main

import (
	"os"

	"github.com/morler/qit/internal/app"
)

var version = "dev"

func main() {
	os.Exit(app.Main(os.Args[1:], version))
}
