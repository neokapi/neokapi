// Command cmd writes host/telemetry/names.json below the repository root that
// its argument names.
package main

import (
	"fmt"
	"os"

	"github.com/neokapi/neokapi/kapi/usagenames"
)

func main() {
	if len(os.Args) != 2 {
		fmt.Fprintln(os.Stderr, "usage: cmd <repository root>")
		os.Exit(2)
	}
	if err := usagenames.Write(os.Args[1]); err != nil {
		fmt.Fprintln(os.Stderr, "usagenames:", err)
		os.Exit(1)
	}
}
