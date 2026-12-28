// Command genplans writes the plan catalog of the pricing pages to a committed
// JSON file. `go generate ./billing` runs it, by the directives in billing/gen.go.
package main

import (
	"flag"
	"log"
	"os"
	"path/filepath"

	"github.com/neokapi/neokapi/bowrain/billing"
)

func main() {
	out := flag.String("out", "", "path to write the plan catalog JSON")
	flag.Parse()
	if *out == "" {
		log.Fatal("genplans: -out is required")
	}

	data, err := billing.MarshalPlanCatalog()
	if err != nil {
		log.Fatalf("genplans: marshal catalog: %v", err)
	}
	if err := os.MkdirAll(filepath.Dir(*out), 0o755); err != nil {
		log.Fatalf("genplans: create output dir: %v", err)
	}
	if err := os.WriteFile(*out, data, 0o644); err != nil {
		log.Fatalf("genplans: write %s: %v", *out, err)
	}
}
