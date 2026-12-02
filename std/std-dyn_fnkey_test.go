// Why: a SharedRef may erase a fn value, and Is and Get trust the type key
// alone, so two fn types that differ only in their flow clause (a flat
// `from a, b` against a per-field `from (r: a, s: b)`) must get two keys; one
// key would hand the flat fn back as the per-field type, whose result the
// caller then keeps past the loan it really holds.
//
// What: TestSTDDYN_FnKeyKeepsFlowClause (built and run in dev and release)
// and TestSTDDYN_FnKeysDistinctAtCompileTime.
//
// How: a const SharedRef erases a flat fn; the program prints Is for the flat
// and the per-field type, then calls Get with the per-field type, which must
// panic (code 8; the process exits 101) before the fn is called. At compile time, consts compare
// erased.Key of the two spellings (and of a per-field clause against the
// same clause with the fields swapped) and must check clean and be false.

package std

import (
	"strings"
	"testing"
)

// fnKeyHead declares the result struct, a flat fn and a per-field fn of the
// same parameters, and the flat fn erased into a const.
const fnKeyHead = `import std.dyn

struct Pair {
    r: &i32
    s: &i32
}

Flat(a: &i32, b: &i32): Pair from a, b {
    return Pair(r: b, s: a)
}

const FB: fn(a: &i32, b: &i32): Pair from a, b = Flat
const R: dyn.SharedRef = dyn.SharedRef.Of(&FB)
`

// fnKeyLeak keeps the r of a per-field fn's result past b, which the
// per-field clause says r does not hold; Clobber reuses Leak's frame.
const fnKeyLeak = `
Leak(f: fn(a: &i32, b: &i32): Pair from (r: a, s: b), a: &i32): &i32 from a {
    b := i32(77)
    p := f(a, &b)
    return p.r
}

Clobber(n: i32): i32 {
    var k := [n, n, n, n, n, n, n, n]
    k[3] = n + 1
    return k[3] + k[7]
}
`

// fnKeyMain reads the flat fn back with its own type, then asks for it as
// the per-field type, which must panic before Leak runs it.
const fnKeyMain = fnKeyHead + fnKeyLeak + `
export Main(sys: &System): WriteError!void {
    flat := R.Is[fn(a: &i32, b: &i32): Pair from a, b]()
    per := R.Is[fn(a: &i32, b: &i32): Pair from (r: a, s: b)]()
    x := i32(5)
    y := i32(6)
    f := *R.Get[fn(a: &i32, b: &i32): Pair from a, b]()
    p := f(&x, &y)
    try sys.Print("{flat} {per} {r} {s}\n", (flat, per, r: *p.r, s: *p.s))
    d := Leak(*R.Get[fn(a: &i32, b: &i32): Pair from (r: a, s: b)](), &x)
    c := Clobber(1234567)
    try sys.Print("leaked {d} {c}\n", (d: *d, c: c))
}
`

// fnKeyPerOnly names only the per-field type, so the program instantiates
// Is and Get for that type alone.
const fnKeyPerOnly = fnKeyHead + fnKeyLeak + `
export Main(sys: &System): WriteError!void {
    per := R.Is[fn(a: &i32, b: &i32): Pair from (r: a, s: b)]()
    try sys.Print("{per}\n", (per: per))
    x := i32(5)
    d := Leak(*R.Get[fn(a: &i32, b: &i32): Pair from (r: a, s: b)](), &x)
    c := Clobber(1234567)
    try sys.Print("leaked {d} {c}\n", (d: *d, c: c))
}
`

// TestSTDDYN_FnKeyKeepsFlowClause: a flat fn erased into a const is its
// own type and not the per-field type, so Get as the per-field type panics
// (code 8) and nothing past it runs, whether or not the program also names
// the flat type.
func TestSTDDYN_FnKeyKeepsFlowClause(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name, src, want string
		flags           []string
	}{
		{"both-dev", fnKeyMain, "true false 6 5\n", nil},
		{"both-release", fnKeyMain, "true false 6 5\n", []string{"--release"}},
		{"per-field-dev", fnKeyPerOnly, "false\n", nil},
		{"per-field-release", fnKeyPerOnly, "false\n", []string{"--release"}},
		{"both-native", fnKeyMain, "true false 6 5\n", []string{"--backend", "native"}},
		{"per-field-native", fnKeyPerOnly, "false\n", []string{"--backend", "native"}},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			dynRun(t, c.src, 101, c.want, "dyn: an erased object recovered as a type it was not made from", c.flags...)
		})
	}
}

// TestSTDDYN_FnKeysDistinctAtCompileTime: erased.Key of fn types that
// differ only in their flow clause differ at compile time, with no internal
// error, and Is on the erased flat fn is false for the per-field type.
func TestSTDDYN_FnKeysDistinctAtCompileTime(t *testing.T) {
	t.Parallel()
	src := "import std.dyn.erased\n" + fnKeyHead + `
const Both: bool = erased.Key[fn(a: &i32, b: &i32): Pair from (r: a, s: b)]() == erased.Key[fn(a: &i32, b: &i32): Pair from a, b]()
const Swapped: bool = erased.Key[fn(a: &i32, b: &i32): Pair from (r: a, s: b)]() == erased.Key[fn(a: &i32, b: &i32): Pair from (r: b, s: a)]()
const Same: bool = erased.Key[fn(a: &i32, b: &i32): Pair from (r: a, s: b)]() == erased.Key[fn(x: &i32, y: &i32): Pair from (r: x, s: y)]()
const PerIs: bool = R.Is[fn(a: &i32, b: &i32): Pair from (r: a, s: b)]()
const FlatIs: bool = R.Is[fn(a: &i32, b: &i32): Pair from a, b]()

export Main(sys: &System): WriteError!void {
    try sys.Print("{Both} {Swapped} {Same} {PerIs} {FlatIs}\n", (Both, Swapped, Same, PerIs, FlatIs))
}
`
	out, status := dynCheck(t, src)
	if status != 0 || strings.Contains(out, "E0000") {
		t.Fatalf("mk check: exit %d\n%s", status, out)
	}
	dynRun(t, src, 0, "false false true false true\n", "")
}
