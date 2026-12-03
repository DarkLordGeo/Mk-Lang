// Why: a type parameter written as an error only inside a generic's body
// (`if E is E | A`) is an error set there, which no caller's check sees; an
// instance that gives it a type that is no set has no meaning, and building
// it must be a diagnostic, never an internal error.
// What: TestSetParamInstance (by reference, by value, a struct argument and
// a nested generic call, each refused with E0701 at the outermost concrete
// call, with the chain), TestSetParamInstanceField,
// TestSetParamInstanceAccepted (set arguments) and TestSetParamFieldReads
// (the declarations a FieldsReader is told, refused or not).
// How: collects a checked and lowered program over srcWorld and reads the
// diagnostics' lines and facts; InstantiateChecked over srcWorld as a
// FieldsReader.

package mono

import (
	"slices"
	"sort"
	"strings"
	"testing"

	"mk/internal/diag"
	"mk/internal/types"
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

// fieldsWorld is srcWorld as a FieldsReader: read holds the key of each
// declaration it is told.
type fieldsWorld struct {
	*srcWorld
	read []string
}

func (w *fieldsWorld) ReadFields(item types.ItemID) {
	w.read = append(w.read, w.items.Get(item).Key.String())
}

// TestSetParamFieldReads: InstantiateChecked tells a FieldsReader every
// struct whose fields it read to judge a struct argument, W and, through
// W's field, In, whether In's field makes it refuse the instance or not.
func TestSetParamFieldReads(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name, field string
		refused     bool
	}{
		{"set", "fn(): E!int", true},
		{"no set", "fn(): ?E", false},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			sw := newSrcWorld(t, "struct In[E] {\n    h: "+c.field+"\n}\n\nstruct W[E] {\n    i: In[E]\n}\n\n"+
				"Mk[T](): int {\n    w: ?W[T] = none\n    _ = w\n    return 1\n}\n")
			fw := &fieldsWorld{srcWorld: sw}
			b, miss := InstantiateChecked(fw, sw.item(t, "Mk"), []types.GenericArg{types.TypeArg(types.Int)}, Options{Validate: true})
			if (miss != nil) != c.refused || (b == nil) != c.refused {
				t.Fatalf("body %v, refusal %+v; want refused %v", b != nil, miss, c.refused)
			}
			slices.Sort(fw.read)
			if want := []string{"m.In", "m.W"}; !slices.Equal(slices.Compact(fw.read), want) {
				t.Fatalf("fields read %q, want %q", fw.read, want)
			}
		})
	}
}
