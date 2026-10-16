// Command jsmin shrinks Quorum's hand-written JavaScript for shipping:
// it drops comments, indentation and blank lines, and nothing else.
//
//	go run ./cmd/jsmin -in web/scripts/quorum.js -out web/static/js/quorum.js
//
// The 15 KB budget applies to what browsers download; the source keeps
// its comments. Line breaks survive, so automatic semicolon insertion
// sees the same program. Like the CSS, the output is committed and CI
// fails if it drifts from the source.
package main

import (
	"flag"
	"fmt"
	"os"
)

func main() {
	in := flag.String("in", "", "source file")
	out := flag.String("out", "", "minified output file")
	flag.Parse()
	if err := run(*in, *out); err != nil {
		fmt.Fprintln(os.Stderr, "jsmin:", err)
		os.Exit(1)
	}
}

func run(in, out string) error {
	if in == "" || out == "" {
		return fmt.Errorf("both -in and -out are required")
	}
	src, err := os.ReadFile(in)
	if err != nil {
		return err
	}
	return os.WriteFile(out, Minify(src), 0o644)
}
