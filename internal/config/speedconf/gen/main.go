// Command gen writes keys_gen.go of package speedconf (go generate in that folder).
package main

import (
	"fmt"
	"os"

	"nmb/internal/config/schema"
	"nmb/internal/config/speedconf/internal/subsetgen"
)

func main() {
	src, err := subsetgen.Render(schema.Load())
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	if err := os.WriteFile("keys_gen.go", src, 0o644); err != nil { // #nosec G306 -- a source file of the module
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
