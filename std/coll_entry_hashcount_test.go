// Why: a map entry exists so that a get-or-insert hashes its key once; an
// entry that looked the key up and then inserted with Set would give the
// same map, so only a count of the hashes shows the difference.
// What: TestCollEntry_HashesKeyOnce, TestCollEntry_TextProbesOnce and
// TestCollEntry_HeaderNamesExports, with collHashCountProgram,
// collProbeCountProgram and the counting fixture collHashCountCore.
// How: a key whose Hash bumps a Cell counts the hashes of HeapMap and Map
// operations, plain and keyed, in dev, --release and the native backend; a
// copy of std whose TableHash and TextProbe bump counters counts the same
// for int keys and for TextMap, whose text keys no user Hash sees; and the
// entry file's header must name every type and method the file exports.

package std

import (
	"os"
	"regexp"
	"strings"
	"testing"
)

// collHashCountProgram counts the hashes of each HeapMap and Map operation
// through a key whose Hash adds 1 to a Cell. Five keys go in first, so the
// table holds them with room for two more and the measured calls do not
// grow it; then forty entry inserts must each hash once, or once plus once
// per live key when the insert grows the table (a growth rehashes them).
const collHashCountProgram = `struct Key {
    id: int
    c: &Cell[int]
}

impl Hash for Key {
    Hash(&self, h: mut Hasher) {
        self.c.Store(self.c.Load() + 1)
        h.U64(Trunc[u64](self.id))
    }
}

impl Eq for Key {
    Eq(&self, o: &Key): bool {
        return self.id == o.id
    }
}

// Took is the hashes counted in c since the last Took.
Took(c: &Cell[int]): int {
    n := c.Load()
    c.Store(0)
    return n
}

Heap(h: &Alloc, c: &Cell[int], keyed: bool, w: mut Writer): OutOfMemory|WriteError!void {
    var m := if keyed { HeapMap[Key, int].NewKeyed(h, HashKey.Of(5, 6)) } else { HeapMap[Key, int].New(h) }
    defer m.Free(h)
    for i in 0..5 {
        try m.Set(h, Key(id: i, c: c), i)
    }
    _ = Took(c)
    k2 := Key(id: 2, c: c)
    var e2 := m.Entry(&k2)
    made := Took(c)
    f2 := e2.Found()
    if v := e2.Value() {
        *v += 10
    }
    present := Took(c)
    k5 := Key(id: 5, c: c)
    var e5 := m.Entry(&k5)
    f5 := e5.Found()
    n5 := e5.Value().IsNone()
    _ = try e5.Insert(h, Key(id: 5, c: c), 50)
    g5 := e5.Found() && *e5.Value().Must() == 50
    absent := Took(c)
    hash := m.KeyHash(&k5)
    keyhash := Took(c)
    g := *m.GetHashed(hash, &k5).Must()
    hashed := Took(c)
    has := m.Has(&k2)
    hasc := Took(c)
    var grows := 0
    var bad := 0
    for i in 6..46 {
        n := m.Len()
        k := Key(id: i, c: c)
        var e := m.Entry(&k)
        _ = try e.Insert(h, Key(id: i, c: c), i)
        t := Took(c)
        if t == 1 + n {
            grows += 1
        } else if t != 1 {
            bad += 1
        }
    }
    try Print(w, "heap {keyed} entry {made} found {f2} {present} insert {f5} {n5} {g5} {absent} keyhash {keyhash} hashed {g} {hashed} has {has} {hasc} grows {grows} bad {bad}\n", (keyed, made, f2, present, f5, n5, g5, absent, keyhash, g, hashed, has, hasc, grows, bad))
}

ArenaMap(a: &Arena, c: &Cell[int], keyed: bool, w: mut Writer): OutOfMemory|WriteError!void {
    var m := if keyed { Map[Key, int].NewKeyed(a, HashKey.Of(5, 6)) } else { Map[Key, int].New(a) }
    for i in 0..5 {
        try m.Set(Key(id: i, c: c), i)
    }
    _ = Took(c)
    k2 := Key(id: 2, c: c)
    var e2 := m.Entry(&k2)
    made := Took(c)
    f2 := e2.Found()
    if v := e2.Value() {
        *v += 10
    }
    present := Took(c)
    k5 := Key(id: 5, c: c)
    var e5 := m.Entry(&k5)
    f5 := e5.Found()
    n5 := e5.Value().IsNone()
    _ = try e5.Insert(Key(id: 5, c: c), 50)
    g5 := e5.Found() && *e5.Value().Must() == 50
    absent := Took(c)
    hash := m.KeyHash(&k5)
    keyhash := Took(c)
    g := *m.GetHashed(hash, &k5).Must()
    hashed := Took(c)
    has := m.Has(&k2)
    hasc := Took(c)
    var grows := 0
    var bad := 0
    for i in 6..46 {
        n := m.Len()
        k := Key(id: i, c: c)
        var e := m.Entry(&k)
        _ = try e.Insert(Key(id: i, c: c), i)
        t := Took(c)
        if t == 1 + n {
            grows += 1
        } else if t != 1 {
            bad += 1
        }
    }
    try Print(w, "arena {keyed} entry {made} found {f2} {present} insert {f5} {n5} {g5} {absent} keyhash {keyhash} hashed {g} {hashed} has {has} {hasc} grows {grows} bad {bad}\n", (keyed, made, f2, present, f5, n5, g5, absent, keyhash, g, hashed, has, hasc, grows, bad))
}

export Main(sys: &System): OutOfMemory|WriteError!void {
    var out := sys.Stdout()
    c := Cell[int].New(0)
    var ar := try Arena.New(sys.heap)
    defer ar.Free()
    for keyed in [false, true] {
        try Heap(ar.Alloc(), &c, keyed, mut out)
        try ArenaMap(&ar, &c, keyed, mut out)
    }
    try out.Flush()
}
`

// collHashCountWant is collHashCountProgram's output: Entry hashes once
// and Found, Value and Insert never; KeyHash and Has once, GetHashed never.
// The forty inserts grow the table three times (at 7, 14 and 28 keys).
const collHashCountWant = `heap false entry 1 found true 0 insert false true true 1 keyhash 1 hashed 50 0 has true 1 grows 3 bad 0
arena false entry 1 found true 0 insert false true true 1 keyhash 1 hashed 50 0 has true 1 grows 3 bad 0
heap true entry 1 found true 0 insert false true true 1 keyhash 1 hashed 50 0 has true 1 grows 3 bad 0
arena true entry 1 found true 0 insert false true true 1 keyhash 1 hashed 50 0 has true 1 grows 3 bad 0
`

// TestCollEntry_HashesKeyOnce: on a HeapMap and a Map, plain and keyed,
// an entry made, read and inserted through hashes its key exactly once,
// GetHashed never hashes, and each entry insert hashes once more than its
// growth's rehash, in a dev build, in --release and with the native
// backend.
func TestCollEntry_HashesKeyOnce(t *testing.T) {
	t.Parallel()
	for _, flags := range [][]string{nil, {"--release"}, {"--backend", "native"}} {
		t.Run(strings.Join(append([]string{"build"}, flags...), " "), func(t *testing.T) {
			t.Parallel()
			r := runNative(t, buildNative(t, nil, collHashCountProgram, flags...), "")
			wantRun(t, r, 0, collHashCountWant)
		})
	}
}

// collHashCountCore holds the counters that the copy of std's TableHash
// and TextProbe bump.
const collHashCountCore = `// Fixture of the hash-count tests: the counters of TableHash and TextProbe.

import std.raw

var CollFixTableHashes: raw.Atomic[u64] = raw.Atomic[u64].New(0)
var CollFixTextProbes: raw.Atomic[u64] = raw.Atomic[u64].New(0)

export CollFixTableHashCount(): u64 {
    return CollFixTableHashes.Load()
}

export CollFixTextProbeCount(): u64 {
    return CollFixTextProbes.Load()
}
`

// collHashCountModule re-exports the counters for user code.
const collHashCountModule = `// Fixture of the hash-count tests: std.core's counters for user code.

import std.core

export Tables(): u64 {
    return core.CollFixTableHashCount()
}

export Texts(): u64 {
    return core.CollFixTextProbeCount()
}
`

// collProbeCountProgram prints, for each operation, how many TableHash
// and TextProbe calls it made: int keys on a HeapMap and a Map, text keys
// on a TextMap, plain and keyed. Three keys go in first, and the measured
// calls add three more, so no call grows the table.
const collProbeCountProgram = `import std.hashcount

struct Mark {
    table: u64
    text: u64
}

Now(): Mark {
    return Mark(table: hashcount.Tables(), text: hashcount.Texts())
}

// Line prints what the calls since at made.
Line(w: mut Writer, what: str, at: &Mark): WriteError!void {
    q := Now()
    t := q.table - at.table
    x := q.text - at.text
    try Print(w, "{what} {t} {x}\n", (what, t, x))
}

Ints(h: &Alloc, a: &Arena, keyed: bool, w: mut Writer): OutOfMemory|WriteError!void {
    var m := if keyed { HeapMap[int, int].NewKeyed(h, HashKey.Of(7, 8)) } else { HeapMap[int, int].New(h) }
    defer m.Free(h)
    var am := if keyed { Map[int, int].NewKeyed(a, HashKey.Of(7, 8)) } else { Map[int, int].New(a) }
    for i in 0..3 {
        try m.Set(h, i, i)
        try am.Set(i, i)
    }
    try Print(w, "ints {keyed}\n", (keyed))
    k1 := 1
    k3 := 3
    var p := Now()
    var e1 := m.Entry(&k1)
    if v := e1.Value() {
        *v += 1
    }
    _ = e1.Found()
    try Line(w, "heap value", &p)
    p = Now()
    var e3 := m.Entry(&k3)
    _ = e3.Value().IsNone()
    _ = try e3.Insert(h, 3, 30)
    _ = e3.Found()
    _ = e3.Value()
    try Line(w, "heap insert", &p)
    p = Now()
    hk := m.KeyHash(&k3)
    try Line(w, "heap keyhash", &p)
    p = Now()
    _ = m.GetHashed(hk, &k3)
    try Line(w, "heap hashed", &p)
    p = Now()
    _ = m.Has(&k3)
    try Line(w, "heap has", &p)
    p = Now()
    var a1 := am.Entry(&k1)
    if v := a1.Value() {
        *v += 1
    }
    try Line(w, "arena value", &p)
    p = Now()
    var a3 := am.Entry(&k3)
    _ = try a3.Insert(3, 30)
    _ = a3.Value()
    try Line(w, "arena insert", &p)
    p = Now()
    ah := am.KeyHash(&k3)
    try Line(w, "arena keyhash", &p)
    p = Now()
    _ = am.GetHashed(ah, &k3)
    try Line(w, "arena hashed", &p)
}

Texts(h: &Alloc, keyed: bool, w: mut Writer): OutOfMemory|WriteError!void {
    var m := if keyed { TextMap[int].NewKeyed(h, HashKey.Of(7, 8)) } else { TextMap[int].New(h) }
    defer m.Free(h)
    for k in ["a", "b", "a key longer than fifteen bytes"] {
        try m.Set(h, k, 1)
    }
    try Print(w, "texts {keyed}\n", (keyed))
    var p := Now()
    var eb := m.Entry("b")
    if v := eb.Value() {
        *v += 1
    }
    _ = eb.Found()
    try Line(w, "text value", &p)
    p = Now()
    var el := m.Entry("another key longer than fifteen bytes")
    _ = el.Value().IsNone()
    _ = try el.Insert(h, 2)
    _ = el.Found()
    _ = el.Value()
    try Line(w, "text insert copied", &p)
    p = Now()
    var es := m.Entry("cd")
    _ = try es.Insert(h, 3)
    try Line(w, "text insert inline", &p)
    p = Now()
    var ee := m.Entry("")
    _ = try ee.Insert(h, 4)
    try Line(w, "text insert empty", &p)
    p = Now()
    th := m.KeyHash("cd")
    try Line(w, "text keyhash", &p)
    p = Now()
    _ = m.GetHashed(th, "cd")
    try Line(w, "text hashed", &p)
    p = Now()
    _ = m.Has("cd")
    try Line(w, "text has", &p)
}

export Main(sys: &System): OutOfMemory|WriteError!void {
    var out := sys.Stdout()
    for keyed in [false, true] {
        try Ints(sys.heap.Alloc(), sys.arena, keyed, mut out)
        try Texts(sys.heap.Alloc(), keyed, mut out)
    }
    try out.Flush()
}
`

// collProbeCountBlock is collProbeCountProgram's output for one keyed
// setting: TableHash and TextProbe calls per operation.
const collProbeCountBlock = `ints %[1]t
heap value 1 0
heap insert 1 0
heap keyhash 1 0
heap hashed 0 0
heap has 1 0
arena value 1 0
arena insert 1 0
arena keyhash 1 0
arena hashed 0 0
texts %[1]t
text value 0 1
text insert copied 0 1
text insert inline 0 1
text insert empty 0 1
text keyhash 0 1
text hashed 0 0
text has 0 1
`

// collHashCountPatch inserts a counter bump as the first statement of the
// function whose header is anchor in std's file path; a missing anchor
// fails the test, so the counts never silently measure nothing.
func collHashCountPatch(t *testing.T, path, anchor, bump string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	src := string(b)
	if strings.Count(src, anchor) != 1 {
		t.Fatalf("%s: %q occurs %d times, want once", path, anchor, strings.Count(src, anchor))
	}
	return strings.Replace(src, anchor, anchor+"    "+bump+"\n", 1)
}

// TestCollEntry_TextProbesOnce: in a copy of std whose TableHash and
// TextProbe count their calls, a HeapMap or Map entry with an int key
// makes one TableHash call through Found, Value and Insert, and a TextMap
// entry one TextProbe and no TableHash, for a copied, an inline and the
// empty key, plain and keyed; KeyHash and Has make one, GetHashed none.
func TestCollEntry_TextProbesOnce(t *testing.T) {
	t.Parallel()
	fixtures := map[string]string{
		"core/tests_hashcount.mk": collHashCountCore,
		"hashcount/hashcount.mk":  collHashCountModule,
		"core/coll_table.mk": collHashCountPatch(t, "core/coll_table.mk",
			"TableHash[K: Hash, V](t: &Table[K, V], k: &K): u64 {\n", "_ = CollFixTableHashes.Add(1)"),
		"core/coll_heap.mk": collHashCountPatch(t, "core/coll_heap.mk",
			"TextProbe[V](t: &Table[TextKey, V], k: str): (hash: u64, key: TextKey) {\n", "_ = CollFixTextProbes.Add(1)"),
	}
	want := strings.ReplaceAll(collProbeCountBlock, "%[1]t", "false") + strings.ReplaceAll(collProbeCountBlock, "%[1]t", "true")
	for _, flags := range [][]string{nil, {"--release"}, {"--backend", "native"}} {
		t.Run(strings.Join(append([]string{"build"}, flags...), " "), func(t *testing.T) {
			t.Parallel()
			r := runNative(t, buildNative(t, fixtures, collProbeCountProgram, flags...), "")
			wantRun(t, r, 0, want)
		})
	}
}

// TestCollEntry_HeaderNamesExports: the What: part of coll_entry.mk's
// header names every type and method the file exports, by its owner and
// name (Map.Entry, MapEntry), so the header says what the file provides.
func TestCollEntry_HeaderNamesExports(t *testing.T) {
	t.Parallel()
	b, err := os.ReadFile("core/coll_entry.mk")
	if err != nil {
		t.Fatal(err)
	}
	src := strings.ReplaceAll(string(b), "\r\n", "\n")
	_, rest, ok := strings.Cut(src, "// What:")
	what, _, ok2 := strings.Cut(rest, "//\n")
	if !ok || !ok2 {
		t.Fatal("core/coll_entry.mk: no What: paragraph")
	}
	what = strings.Join(strings.Fields(strings.ReplaceAll(what, "//", " ")), " ")
	named := regexp.MustCompile(`[A-Za-z][A-Za-z0-9]*(?:\.[A-Za-z][A-Za-z0-9]*)?`)
	words := map[string]bool{}
	for _, w := range named.FindAllString(what, -1) {
		words[w] = true
	}
	exports := regexp.MustCompile(`(?m)^export (?:view struct ([A-Za-z0-9]+)|([A-Za-z0-9]+)\[[^\]]*\]\.([A-Za-z0-9]+)\()`)
	n := 0
	for _, m := range exports.FindAllStringSubmatch(src, -1) {
		name := m[1]
		if name == "" {
			name = m[2] + "." + m[3]
		}
		n++
		if words[name] {
			continue
		}
		// "MapEntry, HeapMapEntry and TextMapEntry with Found, Value and
		// Insert" names the three entry types' methods together.
		if m[1] == "" && strings.HasSuffix(m[2], "Entry") && words[m[2]] && words[m[3]] {
			continue
		}
		t.Errorf("core/coll_entry.mk exports %s, which its What: does not name", name)
	}
	if n == 0 {
		t.Fatal("core/coll_entry.mk: no exports found")
	}
}
