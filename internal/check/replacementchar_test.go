// Why: U+FFFD is a Unicode scalar like any other; a char literal that holds
// it, written as its three UTF-8 bytes, must have its value like the
// escape that names it, not be taken for malformed UTF-8.
//
// What: TestReplacementCharLiteral.
//
// How: checks a body with the literal written both ways, in a binding, a
// const and a match pattern, and compares the char consts recorded.

package check

import (
	"strconv"
	"strings"
	"testing"

	"mk/internal/ast"
	"mk/internal/types"
)

func TestReplacementCharLiteral(t *testing.T) {
	t.Parallel()
	w := newWorld(t, true)
	src := "const R: char = '\uFFFD'\n\nF(c: char): int {\n\ta := '\uFFFD'\n\tb := '\\u{FFFD}'\n\t_ = (a, b, R)\n\tmatch c {\n\t\t'\uFFFD' {\n\t\t\treturn 1\n\t\t}\n\t\t_ {\n\t\t\treturn 0\n\t\t}\n\t}\n}\n"
	b := checkBody(t, w, "", src)
	var got []string
	for _, name := range []string{"R", "F"} {
		body := w.c.Check(b.m, b.item(name))
		ast.Inspect(body.Node, func(n ast.Node) bool {
			if l, ok := n.(*ast.BasicLit); ok && l.Kind == ast.TokChar {
				v := types.NoConst
				if body.Consts != nil {
					v = body.Consts[body.slot(l.ID())]
				}
				if v == types.NoConst {
					got = append(got, "-")
				} else {
					k := w.tab.Consts().Get(v)
					got = append(got, strconv.FormatUint(types.LoadUint(k.Bytes, len(k.Bytes)), 16))
				}
			}
			return n != nil
		})
	}
	if s := strings.Join(got, " "); s != "fffd fffd fffd fffd" {
		t.Fatalf("char consts %q, want four FFFD", s)
	}
}
