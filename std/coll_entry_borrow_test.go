// Why: a map entry holds the slot a key was found at, so the map must not
// change, move or end while the entry or a value it gave lives, and what
// Insert stores must keep its loans alive as long as the map.
// What: TestCollEntry_BorrowRejections, TestCollEntry_BorrowClean and
// TestCollEntry_TypesNameable.
// How: mk check of one program per misuse, on HeapMap, Map and TextMap
// and in a generic body, each judged by its exact diagnostics (line and
// code), with no diagnostic in std; and a program of the same shapes used
// rightly, which must check clean.

package std

import (
	"strings"
	"testing"
)

// TestCollEntry_BorrowRejections: using, re-entering, moving or freeing the
// map while an entry lives, writing the entry's key, using a value an
// entry gave after the map changed, and storing a reference to a local
// through Insert (as Set would) are each rejected with the code a Get or
// Set in the same place draws.
func TestCollEntry_BorrowRejections(t *testing.T) {
	t.Parallel()
	cases := []struct{ name, src, want string }{
		{"map read while entry lives", `F(a: &Alloc, m: mut HeapMap[int, int]): OutOfMemory!void {
    k := 1
    var e := m.Entry(&k)
    n := m.Len()
    _ = try e.Insert(a, k, n)
}
`, "4 E0504"},
		{"has while entry lives", `F(a: &Alloc, m: mut HeapMap[int, int]): OutOfMemory!void {
    k := 1
    var e := m.Entry(&k)
    h := m.Has(&k)
    _ = try e.Insert(a, k, if h { 1 } else { 0 })
}
`, "4 E0504"},
		{"two entries", `F(m: mut HeapMap[int, int]): bool {
    k := 1
    j := 2
    var e := m.Entry(&k)
    var d := m.Entry(&j)
    return e.Found() == d.Found()
}
`, "5 E0501"},
		{"set while entry lives", `F(a: &Alloc, m: mut HeapMap[int, int]): OutOfMemory!void {
    k := 1
    var e := m.Entry(&k)
    try m.Set(a, 2, 2)
    _ = try e.Insert(a, k, 1)
}
`, "4 E0501"},
		{"value after set", `F(a: &Alloc, m: mut HeapMap[int, int]): OutOfMemory!void {
    k := 1
    var e := m.Entry(&k)
    v := try e.Insert(a, k, 5)
    try m.Set(a, 2, 3)
    *v += 1
}
`, "5 E0501"},
		{"free while entry lives", `export Main(sys: &System) {
    a := sys.heap.Alloc()
    var m := HeapMap[int, int].New(a)
    k := 1
    var e := m.Entry(&k)
    m.Free(a)
    Assert(!e.Found())
}
`, "6 E0503"},
		{"key written while entry lives", `F(m: mut HeapMap[int, int]): bool {
    var k := 1
    var e := m.Entry(&k)
    k = 2
    return e.Found()
}
`, "4 E0502"},
		{"entry of a temporary", `F(m: mut HeapMap[int, int]): bool {
    var e := m.Entry(&3)
    return e.Found()
}
`, "2 E0506"},
		{"entry not var", `F(a: &Alloc, m: mut HeapMap[int, int]): OutOfMemory!void {
    k := 1
    e := m.Entry(&k)
    _ = try e.Insert(a, k, 1)
}
`, "4 E0508"},
		{"insert stores a local", `F(a: &Alloc, m: mut HeapMap[&int, int]): OutOfMemory!void {
    x := 5
    rx := &x
    var e := m.Entry(&rx)
    _ = try e.Insert(a, rx, 1)
}

G(a: &Alloc, m: mut HeapMap[&int, int]): OutOfMemory!void {
    x := 5
    try m.Set(a, &x, 1)
}
`, "5 E0505,10 E0505"},
		{"insert stores a local value", `F(a: &Alloc, m: mut HeapMap[int, &int]): OutOfMemory!void {
    x := 5
    k := 1
    var e := m.Entry(&k)
    _ = try e.Insert(a, k, &x)
}
`, "5 E0505"},
		{"arena map", `F(m: mut Map[int, int]): OutOfMemory!void {
    k := 1
    var e := m.Entry(&k)
    n := m.Len()
    _ = try e.Insert(k, n)
}

G(m: mut Map[&int, int]): OutOfMemory!void {
    x := 5
    rx := &x
    var e := m.Entry(&rx)
    _ = try e.Insert(rx, 1)
}
`, "4 E0504,12 E0505"},
		{"text map", `F(a: &Alloc, m: mut TextMap[int]): OutOfMemory!void {
    var e := m.Entry("k")
    n := m.Len()
    _ = try e.Insert(a, n)
}

G(a: &Alloc, m: mut TextMap[&int]): OutOfMemory!void {
    x := 5
    var e := m.Entry("k")
    _ = try e.Insert(a, &x)
}

export Main(sys: &System) {
    a := sys.heap.Alloc()
    var m := TextMap[int].New(a)
    var e := m.Entry("x")
    m.Free(a)
    Assert(!e.Found())
}
`, "3 E0504,10 E0505,17 E0503"},
		{"generic body", `F[K: Hash + Eq + Plain](a: &Alloc, m: mut HeapMap[K, int], k: K): OutOfMemory!void {
    var e := m.Entry(&k)
    n := m.Len()
    _ = try e.Insert(a, k, n)
}
`, "3 E0504"},
		{"arena entry insert of a linear value", `F(m: mut Map[int, Box[int]], b: Box[int]): OutOfMemory!void {
    k := 1
    var e := m.Entry(&k)
    _ = try e.Insert(k, b)
}

G[V](m: mut Map[int, V], v: V): OutOfMemory!void {
    k := 1
    var e := m.Entry(&k)
    _ = try e.Insert(k, v)
}

H(m: mut Map[int, Box[int]], b: Box[int]): OutOfMemory!void {
    try m.Set(1, b)
}

J[V](m: mut Map[int, V], v: V): OutOfMemory!void {
    try m.Set(1, v)
}
`, "4 E0701,10 E0701,14 E0701,18 E0701"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			src := c.src
			if !strings.Contains(src, "export Main") {
				src += "\nexport Main(sys: &System) {\n}\n"
			}
			out, _ := checkProgram(t, nil, src)
			if got := strings.Join(diagCodes(out), ","); got != c.want {
				t.Errorf("diagnostics %q, want %q\n%s", got, c.want, out)
			}
			if strings.Contains(out, "std/") {
				t.Errorf("std drew a diagnostic:\n%s", out)
			}
		})
	}
}

// TestCollEntry_BorrowClean: the same shapes used rightly check clean: the
// map used once the entry and its values are done with, a value used
// before the map changes, a reference stored through Insert whose source
// is a parameter the signature lets into the map, and a generic caller.
func TestCollEntry_BorrowClean(t *testing.T) {
	t.Parallel()
	src := `F(a: &Alloc, m: mut HeapMap[int, int]): OutOfMemory!void {
    k := 1
    var e := m.Entry(&k)
    v := try e.Insert(a, k, 5)
    *v += 1
    try m.Set(a, 2, 3)
    var d := m.Entry(&k)
    if w := d.Value() {
        *w += 1
    }
    n := m.Len()
    h := m.Has(&k)
    Assert(n == 2 && h)
}

G(a: &Alloc, m: mut HeapMap[&int, int], x: &int into m): OutOfMemory!void {
    var e := m.Entry(&x)
    if !e.Found() {
        _ = try e.Insert(a, x, 1)
    }
}

H[K: Hash + Eq + Plain](a: &Alloc, m: mut HeapMap[K, int], k: K): OutOfMemory!void {
    var e := m.Entry(&k)
    if v := e.Value() {
        *v += 1
        return
    }
    _ = try e.Insert(a, k, 1)
}

T(a: &Alloc, m: mut TextMap[int], am: mut Map[int, int]): OutOfMemory!void {
    var e := m.Entry("k")
    _ = try e.Insert(a, 1)
    h := m.KeyHash("k")
    Assert(m.GetHashed(h, "k").IsSome() && m.Has("k"))
    k := 1
    var ae := am.Entry(&k)
    _ = try ae.Insert(k, 1)
    ah := am.KeyHash(&k)
    Assert(am.GetHashed(ah, &k).IsSome())
}

export Main(sys: &System): OutOfMemory!void {
    a := sys.heap.Alloc()
    var m := HeapMap[int, int].New(a)
    defer m.Free(a)
    try F(a, mut m)
    try H(a, mut m, 7)
    var s := HeapMap[str, int].New(a)
    defer s.Free(a)
    try H(a, mut s, "word")
    x := 4
    var r := HeapMap[&int, int].New(a)
    defer r.Free(a)
    try G(a, mut r, &x)
    var tm := TextMap[int].New(a)
    defer tm.Free(a)
    var am := Map[int, int].New(sys.arena)
    try T(a, mut tm, mut am)
}
`
	out, status := checkProgram(t, nil, src)
	if status != 0 || strings.TrimSpace(out) != "" {
		t.Errorf("mk check: status %d\n%s", status, out)
	}
}

// TestCollEntry_TypesNameable: the entry types are prelude names, so a
// helper can return an entry it makes or take one by mut, on every map
// kind, and the program checks clean.
func TestCollEntry_TypesNameable(t *testing.T) {
	t.Parallel()
	src := `R(m: mut HeapMap[int, int], k: &int): HeapMapEntry[int, int] from m, k {
    return m.Entry(k)
}

S(m: mut Map[int, int], k: &int): MapEntry[int, int] from m, k {
    return m.Entry(k)
}

U(m: mut TextMap[int], k: str): TextMapEntry[int] from m, k {
    return m.Entry(k)
}

Bump(e: mut HeapMapEntry[int, int]) {
    if v := e.Value() {
        *v += 1
    }
}

BumpArena(e: mut MapEntry[int, int]) {
    if v := e.Value() {
        *v += 1
    }
}

BumpText(e: mut TextMapEntry[int]) {
    if v := e.Value() {
        *v += 1
    }
}

export Main(sys: &System): OutOfMemory!void {
    a := sys.heap.Alloc()
    var m := HeapMap[int, int].New(a)
    defer m.Free(a)
    try m.Set(a, 1, 1)
    k := 1
    var e := R(mut m, &k)
    Bump(mut e)
    var am := Map[int, int].New(sys.arena)
    try am.Set(1, 1)
    var ae := S(mut am, &k)
    BumpArena(mut ae)
    var tm := TextMap[int].New(a)
    defer tm.Free(a)
    try tm.Set(a, "k", 1)
    var te := U(mut tm, "k")
    BumpText(mut te)
}
`
	out, status := checkProgram(t, nil, src)
	if status != 0 || strings.TrimSpace(out) != "" {
		t.Errorf("mk check: status %d\n%s", status, out)
	}
}
