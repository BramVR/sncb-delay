// Command sncb-delay checks SNCB/NMBS train delays and prepares compensation claims (JSON output).
package main

import (
	"os"

	"github.com/BramVR/sncb-delay/internal/sncb"
)

func main() {
	os.Exit(sncb.Main(os.Args[1:], sncb.DefaultDeps(), os.Stdout))
}
