// Why: `if E is E | A` makes E an error set, so a call that gives E a type
// that is no set (`G(&a)` with `a := 1`) has no instance; mk check accepted
// it and the instance walk stopped with an internal error.
// What: TestSetParamArgumentCheck (the reported form and its variants: by
// value, a struct argument, a nested generic call, a const initializer, and
// the declaration-level forms, each E0701 and never E0000) and
// TestSetParamArgumentRuns (the same generics given error sets build and
// run, each `if E is E | A` deciding as the reference says).
// How: checkText over one-file programs, and buildRunText for the run.

package driver

import (
	"strings"
	"testing"
)

const setArgDecls = `error A
error B

struct P {
    n: int
}

G[E](x: &E): int {
    if E is E | A {
        return 1
    }
    return 0
}

V[E: Plain](x: E): int {
    if E is E | A {
        return 1
    }
    return 0
}

Outer[T](x: &T): int {
    return G(x) + 10
}

struct W[E] {
    f: fn(): E!int
}

H[E](f: fn(): E!int): int {
    return 0
}

Two(): int {
    return 2
}
`

func TestSetParamArgumentCheck(t *testing.T) {
	t.Parallel()
	cases := []struct{ name, body string }{
		{"reported", "    a := 1\n    r := G(&a)\n"},
		{"by value", "    r := V(1)\n"},
		{"struct argument", "    p := P(n: 1)\n    r := G(&p)\n"},
		{"nested generic call", "    a := 1\n    r := Outer(&a)\n"},
		{"call brackets", "    r := H[int](Two)\n"},
		{"type expression", "    w: ?W[int] = none\n    _ = w\n    r := 0\n"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			r := checkText(t, setArgDecls+"\nexport Main(sys: &System): WriteError!void {\n"+c.body+"    try sys.Print(\"{r}\\n\", (r))\n}\n")
			var codes []string
			for _, e := range r.Report.Diags {
				codes = append(codes, e.Diag.Code.String())
			}
			if strings.Join(codes, " ") != "E0701" {
				t.Fatalf("want one E0701, got %v:\n%s", codes, diagLines(r))
			}
		})
	}
	t.Run("const initializer", func(t *testing.T) {
		t.Parallel()
		r := checkText(t, setArgDecls+"\nconst N: int = V(1)\n\nexport Main(sys: &System): WriteError!void {\n    try sys.Print(\"{N}\\n\", (N))\n}\n")
		var codes []string
		for _, e := range r.Report.Diags {
			codes = append(codes, e.Diag.Code.String())
		}
		if strings.Join(codes, " ") != "E0701" {
			t.Fatalf("want one E0701, got %v:\n%s", codes, diagLines(r))
		}
	})
}

func TestSetParamArgumentRuns(t *testing.T) {
	t.Parallel()
	out, errOut, code := buildRunText(t, setArgDecls+`
const N: int = V(A)

export Main(sys: &System): WriteError!void {
    a := A
    b := B
    ab: A | B = B
    r := G(&a)
    s := G(&b)
    u := G(&ab)
    v := V(A) + V(B)
    o := Outer(&a)
    try sys.Print("{r} {s} {u} {v} {o} {N}\n", (r, s, u, v, o, N))
}
`)
	if code != 0 || out != "1 0 1 1 11 1\n" {
		t.Fatalf("exit %d, stdout %q, stderr %q", code, out, errOut)
	}
}
