package main

import (
	"os"
	"testing"
)

func TestMinify(t *testing.T) {
	cases := []struct{ name, in, want string }{
		{"line comment", "\tvar a = 1; // set a\n", "var a=1;\n"},
		{"spaces between words survive", "return typeof x === \"y\";\n", "return typeof x===\"y\";\n"},
		{"plus plus stays apart", "a = b + +c - -d;\n", "a=b+ +c- -d;\n"},
		{"whole-line comment and blank lines", "// head\n\n\tf();\n\n", "f();\n"},
		{"block comment across lines", "/* one\n * two */\ng();\n", "g();\n"},
		{"inline block comment", "a(/* x */ 1);\n", "a(1);\n"},
		{"slashes in strings", `u = "http://x" + 'a // b' + ` + "`c//d`;\n", `u="http://x"+'a // b'+` + "`c//d`;\n"},
		{"escaped quote", `s = "a\" // b";` + "\n", `s="a\" // b";` + "\n"},
		{"regex with slashes", "r = /(^|; )a\\/\\/b=/.test(c); // tail\n", "r=/(^|; )a\\/\\/b=/.test(c);\n"},
		{"regex class with slash", "r = /[/]x/;\n", "r=/[/]x/;\n"},
		{"regex after return", "return /a b/.test(x);\n", "return/a b/.test(x);\n"},
		{"division is not a regex", "x = a / b; // half\n", "x=a/b;\n"},
		{"line breaks survive", "a\nb\n", "a\nb\n"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := string(Minify([]byte(tc.in))); got != tc.want {
				t.Errorf("Minify(%q) = %q, want %q", tc.in, got, tc.want)
			}
		})
	}
}

// TestShippedScriptIsCurrentAndInBudget: the committed output matches
// the source, and what browsers download stays under 15 KB.
func TestShippedScriptIsCurrentAndInBudget(t *testing.T) {
	src, err := os.ReadFile("../../web/scripts/quorum.js")
	if err != nil {
		t.Fatal(err)
	}
	shipped, err := os.ReadFile("../../web/static/js/quorum.js")
	if err != nil {
		t.Fatal(err)
	}
	if string(Minify(src)) != string(shipped) {
		t.Error("web/static/js/quorum.js is stale: run `make js`")
	}
	const budget = 15 * 1024
	if len(shipped) >= budget {
		t.Errorf("shipped quorum.js is %d bytes, budget is < %d", len(shipped), budget)
	}
}
