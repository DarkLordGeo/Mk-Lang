// Why: a type parameter written as an error only inside a generic's body
// (`if E is E | A`) is an error set there, which no caller's check sees; an
// instance that gives it a type that is no set has no meaning, and building
// it must be a diagnostic, never an internal error.
// What: TestSetParamInstance (by reference, by value, a struct argument and
// a nested generic call, each refused with E0701 at the outermost concrete
// call, with the chain) and TestSetParamInstanceAccepted (set arguments).
// How: collects a checked and lowered program over srcWorld and reads the
// diagnostics' lines and facts.

package mono

import (
	"sort"
	"strings"
	"testing"

	"mk/internal/diag"
)

const setArgDecls = `error A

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
`

func TestSetParamInstance(t *testing.T) {
	t.Parallel()
	sw := newSrcWorld(t, setArgDecls+`
Main(): int {
    a := 1
    b: i8 = 2
    p := P(n: 3)
    r := G(&a)
    s := V(2)
    u := G(&p)
    o := Outer(&b)
    return r + s + u + o
}
`)
	_, ds := Collect(sw, sw.limitRoots(), Options{Validate: true})
	var got []string
	for _, d := range ds {
		if d.Code != diag.E0701 {
			t.Fatalf("unexpected %v: %s", d.Code, d.Message)
		}
		p := sw.sm.File(d.At.File).LineCol(d.At.Start)
		ty, _ := d.FactValue("type")
		chain, _ := d.FactValue("chain")
		var names []string
		for _, c := range chain.List {
			names = append(names, c.Str)
		}
		got = append(got, itoa(int32(p.Line))+" "+ty.Str+" "+strings.Join(names, " "))
	}
	sort.Strings(got)
	want := []string{
		"29 int m.Main m.G[int]",
		"30 int m.Main m.V[int]",
		"31 P m.Main m.G[P]",
		"32 i8 m.Main m.Outer[i8] m.G[i8]",
	}
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Fatalf("E0701s:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}

// TestSetParamInstanceField: a generic body that writes W[T], whose field
// names W's parameter in an error set, given int for T, is refused at the
// call, as the body's own set is.
func TestSetParamInstanceField(t *testing.T) {
	t.Parallel()
	sw := newSrcWorld(t, `error A

struct W[E] {
    f: fn(): E!int
}

Mk[T](): int {
    w: ?W[T] = none
    _ = w
    return 1
}

Main(): int {
    a: ?W[A] = none
    _ = a
    return Mk[A]() + Mk[int]()
}
`)
	_, ds := Collect(sw, sw.limitRoots(), Options{Validate: true})
	if len(ds) != 1 || ds[0].Code != diag.E0701 {
		t.Fatalf("want one E0701, got %v", ds)
	}
	p := sw.sm.File(ds[0].At.File).LineCol(ds[0].At.Start)
	if inst, _ := ds[0].FactValue("instance"); p.Line != 16 || inst.Str != "m.Mk[int]" {
		t.Fatalf("E0701 at line %d for %q", p.Line, inst.Str)
	}
}

func TestSetParamInstanceAccepted(t *testing.T) {
	t.Parallel()
	sw := newSrcWorld(t, setArgDecls+`
error B

Main(): int {
    a := A
    b := B
    ab: A | B = B
    return G(&a) + G(&b) + G(&ab) + V(A) + Outer(&b)
}
`)
	_, ds := Collect(sw, sw.limitRoots(), Options{Validate: true})
	for _, d := range ds {
		t.Fatalf("unexpected %v: %s", d.Code, d.Message)
	}
}
