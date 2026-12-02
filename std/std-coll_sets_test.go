// Why: an ordered set must walk its members in key order through every
// split and merge, a hash set must find every member through growth and
// deletion, and the set operations of both must agree with plain set
// algebra.
// What: TestSTDCOLL_SetsDiff (BTreeSet and HeapSet against a Go model, dev,
// release and the native backend), TestSTDCOLL_SetsPanics (the allocator,
// linear-member and FreeEmpty panics), TestSTDCOLL_SetsBlocks (the "sets: "
// test blocks of std.coll: OutOfMemory, release, zero-size and nested
// members, compile-time evaluation) and TestSTDCOLL_SetsBorrows (a set
// changed under a live member reference or iterator is E0501).
// How: a native program and the Go model run the same seeded splitmix64
// operations (c2Mix) on two sets of each kind over int, str and
// all-colliding keys, printing each result and, every few operations, every
// member and the four operations' results; the transcripts must match line
// by line. An ordered walk prints ids in the order met, a hash walk the ids
// it met in ascending id order (a member met twice prints DUP). The panic
// modes run one program per mode, each expected to exit 101 with its
// message.

package std

import (
	"fmt"
	"sort"
	"strings"
	"testing"
)

const setsDiffProgram = `import std.coll

// CONSTS

// SkColl is a key whose Hash is the same for every value, so every key
// collides in a HeapSet, and whose order is the reverse of n's.
struct SkColl {
    n: int
}

impl Hash for SkColl {
    Hash(&self, h: mut Hasher) {
        h.U64(7)
    }
}

impl Eq for SkColl {
    Eq(&self, other: &SkColl): bool {
        return self.n == other.n
    }
}

impl Ord for SkColl {
    Less(&self, other: &SkColl): bool {
        return self.n > other.n
    }
}

B(b: bool): int {
    return if b { 1 } else { 0 }
}

// Id is the index of k in keys, -1 when none.
Id[K: Eq](keys: []K, k: &K): int {
    for i in 0..keys.Len() {
        if k.Eq(&keys[i]) {
            return i
        }
    }
    return -1
}

OptId[K: Eq](keys: []K, o: ?&K): int {
    k := o else {
        return -1
    }
    return Id(keys, k)
}

TakeId[K: Eq + Plain](keys: []K, o: ?K): int {
    k := o else {
        return -1
    }
    return Id(keys, &k)
}

// Walk prints the ids an ordered walk meets, in that order.
Walk[K: Eq](w: mut Writer, tag: str, it: mut coll.BTreeSetIter[K], keys: []K): WriteError!void {
    try Print(w, "{tag}", (tag))
    for {
        x := it.Next() else {
            break
        }
        i := Id(keys, x)
        try Print(w, " {i}", (i))
    }
    try Print(w, "\n", ())
}

WalkOp[K: Ord + Eq](w: mut Writer, tag: str, it: mut coll.BTreeSetOpIter[K], keys: []K): WriteError!void {
    try Print(w, "{tag}", (tag))
    for {
        x := it.Next() else {
            break
        }
        i := Id(keys, x)
        try Print(w, " {i}", (i))
    }
    try Print(w, "\n", ())
}

// Marks prints the ids seen marks, ascending, after tag.
Marks(w: mut Writer, tag: str, seen: []bool): WriteError!void {
    try Print(w, "{tag}", (tag))
    for i in 0..seen.Len() {
        if seen[i] {
            try Print(w, " {i}", (i))
        }
    }
    try Print(w, "\n", ())
}

// Seen is a fresh all-false mark per key.
Seen(ar: &Arena, n: int): OutOfMemory!mut []bool {
    var l := List[bool].New(ar)
    try l.Resize(n, false)
    return l.Done()
}

// Mark records the member x of a hash walk; a member met twice is a DUP.
Mark[K: Eq](w: mut Writer, seen: mut []bool, keys: []K, x: &K): WriteError!void {
    i := Id(keys, x)
    if seen[i] {
        try Print(w, "DUP {i}\n", (i))
    }
    seen[i] = true
}

HashWalk[K: Hash + Eq](w: mut Writer, ar: &Arena, tag: str, it: mut coll.HeapSetIter[K], keys: []K): OutOfMemory|WriteError!void {
    var seen := try Seen(ar, keys.Len())
    for {
        x := it.Next() else {
            break
        }
        try Mark(w, seen, keys, x)
    }
    try Marks(w, tag, seen[..])
}

HashOp[K: Hash + Eq](w: mut Writer, ar: &Arena, tag: str, it: mut coll.HeapSetOpIter[K], keys: []K): OutOfMemory|WriteError!void {
    var seen := try Seen(ar, keys.Len())
    for {
        x := it.Next() else {
            break
        }
        try Mark(w, seen, keys, x)
    }
    try Marks(w, tag, seen[..])
}

// Dump prints every member of the four sets and the four operations of
// each kind.
Dump[K: Hash + Ord + Eq](w: mut Writer, ar: &Arena, a: &coll.BTreeSet[K], b: &coll.BTreeSet[K], ha: &coll.HeapSet[K], hb: &coll.HeapSet[K], keys: []K): OutOfMemory|WriteError!void {
    na := a.Len()
    nb := b.Len()
    nha := ha.Len()
    nhb := hb.Len()
    try Print(w, "D {na} {nb} {nha} {nhb}\n", (na, nb, nha, nhb))
    var ia := a.Iter()
    try Walk(w, "a", mut ia, keys)
    var ib := b.Iter()
    try Walk(w, "b", mut ib, keys)
    var hia := ha.Iter()
    try HashWalk(w, ar, "ha", mut hia, keys)
    var hib := hb.Iter()
    try HashWalk(w, ar, "hb", mut hib, keys)
    var u := a.Union(b)
    try WalkOp(w, "u", mut u, keys)
    var n := a.Intersection(b)
    try WalkOp(w, "n", mut n, keys)
    var d := a.Difference(b)
    try WalkOp(w, "d", mut d, keys)
    var e := b.Difference(a)
    try WalkOp(w, "e", mut e, keys)
    var x := a.SymmetricDifference(b)
    try WalkOp(w, "x", mut x, keys)
    var hu := ha.Union(hb)
    try HashOp(w, ar, "hu", mut hu, keys)
    var hn := ha.Intersection(hb)
    try HashOp(w, ar, "hn", mut hn, keys)
    var hd := ha.Difference(hb)
    try HashOp(w, ar, "hd", mut hd, keys)
    var he := hb.Difference(ha)
    try HashOp(w, ar, "he", mut he, keys)
    var hx := ha.SymmetricDifference(hb)
    try HashOp(w, ar, "hx", mut hx, keys)
}

// Drive runs ops seeded operations over keys on two BTreeSets and two
// HeapSets in lockstep, a with ha and b with hb, then removes every key.
Drive[K: Hash + Ord + Eq + Plain](w: mut Writer, h: &Alloc, ar: &Arena, keys: []K, ops: int, seed: u64, dump: int): OutOfMemory|WriteError!void {
    var a := coll.BTreeSet[K].New(ar)
    var b := coll.BTreeSet[K].New(ar)
    var ha := coll.HeapSet[K].New(h)
    onerr ha.Free(h)
    var hb := coll.HeapSet[K].New(h)
    onerr hb.Free(h)
    nk := keys.Len()
    var s := seed
    for op in 0..ops {
        s = s +% GOLD
        r := Mix(s)
        id := Trunc[int](r % Trunc[u64](nk))
        id2 := Trunc[int]((r >> 16) % Trunc[u64](nk))
        what := Trunc[int]((r >> 40) % 16)
        k := keys[id]
        if what < 4 {
            x := B(try a.Add(k))
            y := B(try ha.Add(h, keys[id]))
            try Print(w, "A {id} {x} {y}\n", (id, x, y))
        } else if what < 6 || what >= 14 {
            x := B(try b.Add(k))
            y := B(try hb.Add(h, keys[id]))
            try Print(w, "B {id} {x} {y}\n", (id, x, y))
        } else if what < 8 {
            x := B(a.Remove(&k))
            y := B(ha.Remove(&k))
            try Print(w, "XA {id} {x} {y}\n", (id, x, y))
        } else if what == 8 {
            x := B(b.Remove(&k))
            y := B(hb.Remove(&k))
            try Print(w, "XB {id} {x} {y}\n", (id, x, y))
        } else if what == 9 {
            x := TakeId(keys, a.Take(&k))
            y := TakeId(keys, ha.Take(&k))
            try Print(w, "T {id} {x} {y}\n", (id, x, y))
        } else if what == 10 {
            x := B(a.Has(&k))
            y := B(ha.Has(&k))
            u := B(b.Has(&k))
            v := B(hb.Has(&k))
            try Print(w, "H {id} {x} {y} {u} {v}\n", (id, x, y, u, v))
        } else if what == 11 {
            na := a.Len()
            nha := ha.Len()
            f := OptId(keys, a.First())
            l := OptId(keys, a.Last())
            g := OptId(keys, b.First())
            m := OptId(keys, b.Last())
            try Print(w, "L {na} {nha} {f} {l} {g} {m}\n", (na, nha, f, l, g, m))
        } else if what == 12 {
            k2 := keys[id2]
            var it := a.Range(&k, &k2)
            try Print(w, "R {id} {id2}:", (id, id2))
            try Walk(w, "", mut it, keys)
        } else {
            ab := B(a.IsSubset(&b))
            ba := B(b.IsSubset(&a))
            dj := B(a.IsDisjoint(&b))
            hab := B(ha.IsSubset(&hb))
            hba := B(hb.IsSubset(&ha))
            hdj := B(ha.IsDisjoint(&hb))
            try Print(w, "S {ab} {ba} {dj} {hab} {hba} {hdj}\n", (ab, ba, dj, hab, hba, hdj))
        }
        if op % dump == dump - 1 {
            try Dump(w, ar, &a, &b, &ha, &hb, keys)
        }
    }
    try Dump(w, ar, &a, &b, &ha, &hb, keys)
    for id in 0..nk {
        k := keys[id]
        x := B(a.Remove(&k))
        y := B(ha.Remove(&k))
        u := B(b.Remove(&k))
        v := B(hb.Remove(&k))
        try Print(w, "Z {id} {x} {y} {u} {v}\n", (id, x, y, u, v))
    }
    try Dump(w, ar, &a, &b, &ha, &hb, keys)
    ha.FreeEmpty(h)
    hb.FreeEmpty(h)
}

export Main(sys: &System): OutOfMemory|WriteError!void {
    var out := sys.Stdout()
    h := sys.heap.Alloc()
    var ints := List[int].New(sys.arena)
    for i in 0..NK {
        try ints.Push(i * 7919 % 1009 - 500)
    }
    var strs := List[str].New(sys.arena)
    var sp := KEYS.Split("|")
    for s := sp.Next() {
        try strs.Push(s)
    }
    Assert(strs.Len() == NK)
    var colls := List[SkColl].New(sys.arena)
    for i in 0..NCOLL {
        try colls.Push(SkColl(n: i))
    }
    try Print(mut out, "T small\n", ())
    try Drive(mut out, h, sys.arena, ints.Items()[0..8], OPS / 4, SEED, 50)
    try Print(mut out, "T int\n", ())
    try Drive(mut out, h, sys.arena, ints.Items(), OPS, SEED, 397)
    try Print(mut out, "T str\n", ())
    try Drive(mut out, h, sys.arena, strs.Items(), OPS, SEED ^ 0x5555, 411)
    try Print(mut out, "T coll\n", ())
    try Drive(mut out, h, sys.arena, colls.Items(), OPS / 4, SEED ^ 0xAAAA, 101)
    out.Flush() else {
    }
}
`

// setsModel is the Go model of one key type's Drive: two sets of ids, and
// the order of the keys.
type setsModel struct {
	a, b map[int]bool
	less func(i, j int) bool
	nk   int
}

// sorted is s's ids in key order (ordered walks) or id order (hash walks).
func (m *setsModel) sorted(s map[int]bool, byKey bool) []int {
	ids := make([]int, 0, len(s))
	for id := range s {
		ids = append(ids, id)
	}
	if byKey {
		sort.Slice(ids, func(x, y int) bool { return m.less(ids[x], ids[y]) })
	} else {
		sort.Ints(ids)
	}
	return ids
}

func setsLine(b *strings.Builder, tag string, ids []int) {
	b.WriteString(tag)
	for _, id := range ids {
		fmt.Fprintf(b, " %d", id)
	}
	b.WriteString("\n")
}

// setsOp is the members of an operation on x and y: op 'u', 'n', 'd'
// (x minus y) or 'x'.
func setsOp(x, y map[int]bool, op byte) map[int]bool {
	r := map[int]bool{}
	for id := range x {
		if op == 'u' || (op == 'n') == y[id] {
			r[id] = true
		}
	}
	if op == 'u' || op == 'x' {
		for id := range y {
			if !x[id] {
				r[id] = true
			}
		}
	}
	return r
}

func setsSubset(x, y map[int]bool) bool {
	for id := range x {
		if !y[id] {
			return false
		}
	}
	return true
}

func setsDisjoint(x, y map[int]bool) bool {
	return len(setsOp(x, y, 'n')) == 0
}

func (m *setsModel) dump(b *strings.Builder) {
	fmt.Fprintf(b, "D %d %d %d %d\n", len(m.a), len(m.b), len(m.a), len(m.b))
	setsLine(b, "a", m.sorted(m.a, true))
	setsLine(b, "b", m.sorted(m.b, true))
	setsLine(b, "ha", m.sorted(m.a, false))
	setsLine(b, "hb", m.sorted(m.b, false))
	for _, o := range []struct {
		tag  string
		x, y map[int]bool
		op   byte
	}{{"u", m.a, m.b, 'u'}, {"n", m.a, m.b, 'n'}, {"d", m.a, m.b, 'd'}, {"e", m.b, m.a, 'd'}, {"x", m.a, m.b, 'x'}} {
		setsLine(b, o.tag, m.sorted(setsOp(o.x, o.y, o.op), true))
	}
	for _, o := range []struct {
		tag  string
		x, y map[int]bool
		op   byte
	}{{"hu", m.a, m.b, 'u'}, {"hn", m.a, m.b, 'n'}, {"hd", m.a, m.b, 'd'}, {"he", m.b, m.a, 'd'}, {"hx", m.a, m.b, 'x'}} {
		setsLine(b, o.tag, m.sorted(setsOp(o.x, o.y, o.op), false))
	}
}

func setsB(v bool) int {
	if v {
		return 1
	}
	return 0
}

// add puts id in s and reports whether it was absent.
func setsAdd(s map[int]bool, id int) int {
	if s[id] {
		return 0
	}
	s[id] = true
	return 1
}

func setsRemove(s map[int]bool, id int) int {
	if !s[id] {
		return 0
	}
	delete(s, id)
	return 1
}

// edge is the first (last when last is set) id of s in key order, -1 when
// s is empty.
func (m *setsModel) edge(s map[int]bool, last bool) int {
	ids := m.sorted(s, true)
	if len(ids) == 0 {
		return -1
	}
	if last {
		return ids[len(ids)-1]
	}
	return ids[0]
}

// setsDrive is the model of the program's Drive over nk keys ordered by
// less.
func setsDrive(b *strings.Builder, nk int, less func(i, j int) bool, ops int, seed uint64, dump int) {
	m := &setsModel{a: map[int]bool{}, b: map[int]bool{}, less: less, nk: nk}
	s := seed
	for op := 0; op < ops; op++ {
		s += c2Gold
		r := c2Mix(s)
		id := int(r % uint64(nk))
		id2 := int((r >> 16) % uint64(nk))
		what := int((r >> 40) % 16)
		switch {
		case what < 4:
			x := setsAdd(m.a, id)
			fmt.Fprintf(b, "A %d %d %d\n", id, x, x)
		case what < 6 || what >= 14:
			x := setsAdd(m.b, id)
			fmt.Fprintf(b, "B %d %d %d\n", id, x, x)
		case what < 8:
			x := setsRemove(m.a, id)
			fmt.Fprintf(b, "XA %d %d %d\n", id, x, x)
		case what == 8:
			x := setsRemove(m.b, id)
			fmt.Fprintf(b, "XB %d %d %d\n", id, x, x)
		case what == 9:
			x := -1
			if setsRemove(m.a, id) == 1 {
				x = id
			}
			fmt.Fprintf(b, "T %d %d %d\n", id, x, x)
		case what == 10:
			x, u := setsB(m.a[id]), setsB(m.b[id])
			fmt.Fprintf(b, "H %d %d %d %d %d\n", id, x, x, u, u)
		case what == 11:
			fmt.Fprintf(b, "L %d %d %d %d %d %d\n", len(m.a), len(m.a), m.edge(m.a, false), m.edge(m.a, true), m.edge(m.b, false), m.edge(m.b, true))
		case what == 12:
			fmt.Fprintf(b, "R %d %d:", id, id2)
			var in []int
			if less(id, id2) {
				for _, x := range m.sorted(m.a, true) {
					if !less(x, id) && less(x, id2) {
						in = append(in, x)
					}
				}
			}
			setsLine(b, "", in)
		default:
			ab, ba, dj := setsB(setsSubset(m.a, m.b)), setsB(setsSubset(m.b, m.a)), setsB(setsDisjoint(m.a, m.b))
			fmt.Fprintf(b, "S %d %d %d %d %d %d\n", ab, ba, dj, ab, ba, dj)
		}
		if op%dump == dump-1 {
			m.dump(b)
		}
	}
	m.dump(b)
	for id := 0; id < nk; id++ {
		x, u := setsRemove(m.a, id), setsRemove(m.b, id)
		fmt.Fprintf(b, "Z %d %d %d %d %d\n", id, x, x, u, u)
	}
	m.dump(b)
}

// setsIntKey is the program's int key of id: a permutation of -500..508,
// so key order differs from id order.
func setsIntKey(id int) int {
	return id*7919%1009 - 500
}

// setsStrKeys is the program's str keys: short ones alternating with ones
// past sixteen bytes.
func setsStrKeys(nk int) []string {
	keys := make([]string, nk)
	for i := range keys {
		if i%2 == 0 {
			keys[i] = fmt.Sprintf("k%d", i)
		} else {
			keys[i] = fmt.Sprintf("a longer key, past sixteen bytes, number %d", i)
		}
	}
	return keys
}

func setsDiffModel(seed uint64, nk, ncoll, ops int) string {
	var b strings.Builder
	intLess := func(i, j int) bool { return setsIntKey(i) < setsIntKey(j) }
	strs := setsStrKeys(nk)
	b.WriteString("T small\n")
	setsDrive(&b, 8, intLess, ops/4, seed, 50)
	b.WriteString("T int\n")
	setsDrive(&b, nk, intLess, ops, seed, 397)
	b.WriteString("T str\n")
	setsDrive(&b, nk, func(i, j int) bool { return strs[i] < strs[j] }, ops, seed^0x5555, 411)
	b.WriteString("T coll\n")
	setsDrive(&b, ncoll, func(i, j int) bool { return i > j }, ops/4, seed^0xAAAA, 101)
	return b.String()
}

// setsFlags are the builds the programs run under: dev, release and the
// native backend.
var setsFlags = [][]string{nil, {"--release"}, {"--backend", "native"}}

func setsFlagName(flags []string) string {
	if len(flags) == 0 {
		return "dev"
	}
	return strings.TrimLeft(flags[len(flags)-1], "-")
}

// TestSTDCOLL_SetsDiff: BTreeSet and HeapSet against the Go model over
// seeded Add, Remove, Take, Has, Len, First, Last, Range, IsSubset and
// IsDisjoint on two sets of each kind, with every member and Union,
// Intersection, Difference (both ways) and SymmetricDifference every few
// operations, then every key removed: 8 int keys (heavy reuse of freed
// nodes and slots), 600 int and 600 str keys (deeper trees, table growth,
// short and long text keys), and 40 keys that all collide in the hash set
// and order in reverse.
func TestSTDCOLL_SetsDiff(t *testing.T) {
	t.Parallel()
	for _, seed := range []uint64{1, 0xDEADBEEF} {
		const nk, ncoll, ops = 600, 40, 12000
		src := c2Program(setsDiffProgram, map[string]string{
			"SEED: u64": fmt.Sprint(seed), "OPS": fmt.Sprint(ops), "NK": fmt.Sprint(nk), "NCOLL": fmt.Sprint(ncoll),
			"KEYS: str": fmt.Sprintf("%q", strings.Join(setsStrKeys(nk), "|"))})
		want := setsDiffModel(seed, nk, ncoll, ops)
		for _, flags := range setsFlags {
			t.Run(fmt.Sprintf("seed-%x/%s", seed, setsFlagName(flags)), func(t *testing.T) {
				t.Parallel()
				diffLines(t, collRun(t, src, flags...), want)
			})
		}
	}
}

const setsPanicProgram = `import std.coll

// SpLin is linear and Free.
linear struct SpLin {
    n: int
}

impl Free for SpLin {
    Free(self, a: &Alloc) {
        SpLin(n: _) := self
    }
}

impl Hash for SpLin {
    Hash(&self, h: mut Hasher) {
        h.U64(Trunc[u64](self.n))
    }
}

impl Eq for SpLin {
    Eq(&self, other: &SpLin): bool {
        return self.n == other.n
    }
}

impl Ord for SpLin {
    Less(&self, other: &SpLin): bool {
        return self.n < other.n
    }
}

// SpBare is linear and not Free.
linear struct SpBare {
    n: int
}

impl Hash for SpBare {
    Hash(&self, h: mut Hasher) {
        h.U64(Trunc[u64](self.n))
    }
}

impl Eq for SpBare {
    Eq(&self, other: &SpBare): bool {
        return self.n == other.n
    }
}

Fill(s: mut coll.HeapSet[int], h: &Alloc, n: int) {
    for i in 0..n {
        _ = s.Add(h, i) else {
            Panic("out of memory")
        }
    }
}

Mode(sys: &System, which: str) {
    h := sys.heap.Alloc()
    w := sys.arena.Alloc()
    if which == "Add" {
        var s := coll.HeapSet[int].New(h)
        _ = s.Add(w, 1) else {
            false
        }
        s.Free(h)
    } else if which == "Free" {
        var s := coll.HeapSet[int].New(h)
        Fill(mut s, h, 3)
        s.Free(w)
    } else if which == "FreeEmpty" {
        s := coll.HeapSet[int].New(h)
        s.FreeEmpty(w)
    } else if which == "FreeEach" {
        var s := coll.HeapSet[int].New(h)
        Fill(mut s, h, 3)
        s.FreeEach(w, fn(x: int) { Assert(x < 0) })
    } else if which == "FreeEmpty.nonempty" {
        var s := coll.HeapSet[int].New(h)
        Fill(mut s, h, 1)
        s.FreeEmpty(h)
    } else if which == "Remove.linear" {
        var s := coll.HeapSet[SpLin].New(h)
        _ = s.Add(h, SpLin(n: 1)) else {
            Panic("out of memory")
        }
        probe := SpLin(n: 1)
        _ = s.Remove(&probe)
        SpLin(n: _) := probe
        s.Free(h)
    } else if which == "Take.linear" {
        var s := coll.HeapSet[SpLin].New(h)
        _ = s.Add(h, SpLin(n: 1)) else {
            Panic("out of memory")
        }
        _ = s.Add(h, SpLin(n: 1)) else {
            Panic("out of memory")
        }
        probe := SpLin(n: 1)
        got := s.Take(&probe).Must()
        SpLin(n: _) := probe
        SpLin(n: m) := got
        Assert(m == 1 && s.Len() == 0)
        s.FreeEmpty(h)
    } else if which == "Add.bare" {
        var s := coll.HeapSet[SpBare].New(h)
        _ = s.Add(h, SpBare(n: 1)) else {
            Panic("out of memory")
        }
        _ = s.Add(h, SpBare(n: 1)) else {
            Panic("out of memory")
        }
        s.FreeEach(h, fn(x: SpBare) {
            SpBare(n: _) := x
        })
    } else if which == "BTreeSet.Add.linear" {
        var s := coll.BTreeSet[SpLin].New(sys.arena)
        x := SpLin(n: 1)
        _ = s.Add(x) else {
            SpLin(n: _) := x
            return
        }
    }
}

export Main(sys: &System) {
    var out := sys.Stdout()
    which := sys.args[1]
    Print(mut out, "before\n") else {
        return
    }
    out.Flush() else {
        return
    }
    Mode(sys, which)
    Print(mut out, "after\n") else {
        return
    }
    out.Flush() else {
    }
}
`

// TestSTDCOLL_SetsPanics: a HeapSet call with an allocator other than
// New's panics (code 12) before it changes anything; FreeEmpty of a
// non-empty set panics; a call that would lose a linear member panics
// instead: Remove dropping one (code 8), Add releasing a given member that
// is not Free (code 11), BTreeSet.Add storing one in the arena (code 8).
// Take hands a linear member back without a panic.
func TestSTDCOLL_SetsPanics(t *testing.T) {
	t.Parallel()
	cases := []struct {
		mode string
		msg  string // "" means no panic: exit 0 and "after"
	}{
		{"Add", "HeapSet.Add"},
		{"Free", "HeapSet.Free"},
		{"FreeEmpty", "HeapSet.FreeEmpty"},
		{"FreeEach", "HeapSet.FreeEach"},
		{"FreeEmpty.nonempty", "HeapSet.FreeEmpty of a non-empty set"},
		{"Remove.linear", "HeapSet.Remove would drop a linear member"},
		{"Take.linear", ""},
		{"Add.bare", "release of a linear value that is not Free"},
		{"BTreeSet.Add.linear", "BTreeSet.Add of a linear member"},
	}
	for _, flags := range setsFlags {
		t.Run(setsFlagName(flags), func(t *testing.T) {
			t.Parallel()
			exe := collBuild(t, setsPanicProgram, flags...)
			for _, c := range cases {
				code, stdout, stderr := collOwnerRun(t, exe, c.mode)
				if !strings.HasPrefix(stdout, "before\n") {
					t.Fatalf("%s: stdout %q, want it to start with before", c.mode, stdout)
				}
				if c.msg == "" {
					if code != 0 || !strings.Contains(stdout, "after") {
						t.Errorf("%s: exit %d, stdout %q, stderr %q; want exit 0 and after", c.mode, code, stdout, stderr)
					}
					continue
				}
				if code != 101 || !strings.Contains(stderr, "panic: ") || !strings.Contains(stderr, c.msg) ||
					strings.Contains(stderr, "assert") || strings.Contains(stdout, "after") {
					t.Errorf("%s: exit %d, stdout %q, stderr %q; want 101, no after, no assertion, and %q", c.mode, code, stdout, stderr, c.msg)
				}
			}
		})
	}
}

// setsBlocks are the test blocks of std/coll/tests_sets.mk; each must run
// and pass.
var setsBlocks = []string{
	"sets: BTreeSet.Add under OutOfMemory keeps the set",
	"sets: HeapSet.Add under OutOfMemory keeps the set and hands x back",
	"sets: HeapSet frees what its members own",
	"sets: zero-size and nested members",
	"sets: compile-time evaluation",
}

// TestSTDCOLL_SetsBlocks: mk test --std=std.coll runs every "sets: " block
// of std.coll and each passes, dev, release and the native backend.
func TestSTDCOLL_SetsBlocks(t *testing.T) {
	t.Parallel()
	for _, flags := range setsFlags {
		t.Run(setsFlagName(flags), func(t *testing.T) {
			t.Parallel()
			root := t.TempDir()
			stdDir := copyStd(t, root, nil)
			args := append([]string{"test", "--std=std.coll", "-run", "sets: "}, flags...)
			out, status := mkCmd(t, root, stdDir, args...)
			if strings.Contains(out, "no usable LLVM") {
				t.Skipf("needs the LLVM toolchain: %s", out)
			}
			if status != 0 {
				t.Fatalf("mk %s: exit %d\n%s", strings.Join(args, " "), status, out)
			}
			for _, name := range setsBlocks {
				if !strings.Contains(out, "PASS std.coll \""+name+"\"") {
					t.Errorf("block %q did not pass\n%s", name, out)
				}
			}
		})
	}
}

// setsBorrowB and setsBorrowH wrap a body in a function that holds two
// BTreeSets or two HeapSets, s and o, each with the member 1.
const setsBorrowB = `import std.coll

F(a: &Arena): OutOfMemory!void {
    var s := coll.BTreeSet[int].New(a)
    var o := coll.BTreeSet[int].New(a)
    _ = try s.Add(1)
    _ = try o.Add(1)
%s
}
`

const setsBorrowH = `import std.coll

F(h: &Alloc): OutOfMemory!void {
    var s := coll.HeapSet[int].New(h)
    onerr s.Free(h)
    var o := coll.HeapSet[int].New(h)
    onerr o.Free(h)
    _ = try s.Add(h, 1)
    _ = try o.Add(h, 1)
%s
    s.Free(h)
    o.Free(h)
}
`

// TestSTDCOLL_SetsBorrows: every member reference and iterator of a set
// borrows the set (both sets, for the operations), so a call that changes
// a set while one is still used is E0501; the same uses with the change
// after them check clean. A HeapSet that grew under a live reference would
// leave it dangling.
func TestSTDCOLL_SetsBorrows(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name, wrap, body string
		ok               bool
	}{
		{"BTreeSet.Add under an Iter member", setsBorrowB, "    var it := s.Iter()\n    if x := it.Next() {\n        _ = try s.Add(9)\n        _ = *x\n    }", false},
		{"BTreeSet.Remove between Iter steps", setsBorrowB, "    var it := s.Iter()\n    _ = it.Next()\n    _ = s.Remove(&1)\n    _ = it.Next()", false},
		{"BTreeSet.Take under a Range member", setsBorrowB, "    var r := s.Range(&0, &10)\n    if x := r.Next() {\n        _ = s.Take(&1)\n        _ = *x\n    }", false},
		{"BTreeSet.Remove under First", setsBorrowB, "    if f := s.First() {\n        _ = s.Remove(&1)\n        _ = *f\n    }", false},
		{"BTreeSet.Add to other under a Union member", setsBorrowB, "    var u := s.Union(&o)\n    if x := u.Next() {\n        _ = try o.Add(5)\n        _ = *x\n    }", false},
		{"BTreeSet.Remove from self between Difference steps", setsBorrowB, "    var d := s.Difference(&o)\n    _ = d.Next()\n    _ = s.Remove(&1)\n    _ = d.Next()", false},
		{"HeapSet.Add under an Iter member", setsBorrowH, "    var it := s.Iter()\n    if x := it.Next() {\n        _ = try s.Add(h, 9)\n        _ = *x\n    }", false},
		{"HeapSet.Take between Iter steps", setsBorrowH, "    var it := s.Iter()\n    _ = it.Next()\n    _ = s.Take(&1)\n    _ = it.Next()", false},
		{"HeapSet.Remove from other under an Intersection member", setsBorrowH, "    var n := s.Intersection(&o)\n    if x := n.Next() {\n        _ = o.Remove(&1)\n        _ = *x\n    }", false},
		{"HeapSet.Add to self between Union steps", setsBorrowH, "    var u := s.Union(&o)\n    _ = u.Next()\n    _ = try s.Add(h, 7)\n    _ = u.Next()", false},
		{"BTreeSet changes after the last use", setsBorrowB, "    var it := s.Iter()\n    if x := it.Next() {\n        _ = *x\n    }\n    var u := s.Union(&o)\n    _ = u.Next()\n    _ = try s.Add(9)\n    _ = try o.Add(9)", true},
		{"HeapSet changes after the last use", setsBorrowH, "    var it := s.Iter()\n    if x := it.Next() {\n        _ = *x\n    }\n    var u := s.SymmetricDifference(&o)\n    _ = u.Next()\n    _ = try s.Add(h, 9)\n    _ = o.Remove(&1)", true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			out, status := checkTree(t, nil, fmt.Sprintf(c.wrap, c.body))
			if c.ok {
				if status != 0 {
					t.Fatalf("exit %d, want a clean check\n%s", status, out)
				}
				return
			}
			if status == 0 || !strings.Contains(out, "E0501") {
				t.Fatalf("exit %d, want E0501\n%s", status, out)
			}
		})
	}
}
