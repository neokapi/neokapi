// Command gents writes the TypeScript tables generated from package pseudo.
package main

import (
	"flag"
	"log"
	"os"

	"github.com/neokapi/neokapi/core/pseudo"
)

func main() {
	out := flag.String("out", "", "file to write")
	flag.Parse()
	if *out == "" {
		log.Fatal("gents: -out is required")
	}
	if err := os.WriteFile(*out, []byte(pseudo.TypeScriptTables()), 0o644); err != nil {
		log.Fatal(err)
	}
}
