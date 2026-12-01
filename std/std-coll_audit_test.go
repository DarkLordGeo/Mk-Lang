// Why: std.coll and std.mem container invariants (safe IterMut exclusivity,
// HeapPool linearity, SmallList/HeapSmallList moves and alignment/ZST, and
// 1,000-case differential fidelity in eval and release) need 4-angle coverage.
//
// What: TestStdCollAudit_IterMutPositive, TestStdCollAudit_IterMutBorrowNegative,
// TestStdCollAudit_HeapPoolLinearNoLeak, TestStdCollAudit_SmallListAlignZstMoveEval,
// TestStdCollAudit_SmallListExtendLinearRejectsE0701, and TestStdCollAudit_Differential1000.
//
// How: builds and checks targeted negative/positive/differential Mk programs
// using collRun/dynCheck across dev, release, and compile-time eval.

package std

import (
	"strings"
	"testing"
)

func TestStdCollAudit_IterMutPositive(t *testing.T) {
	t.Parallel()
	src := `import std.coll
import std.mem

struct Item {
    k: int
    v: int
}

export Main(sys: &System): OutOfMemory!void {
    a := sys.arena
    h := sys.heap.Alloc()

    // 1. List.IterMut
    var lst := List[int].New(a)
    for i in 0..10 {
        try lst.Push(i)
    }
    for x in lst.IterMut() {
        *x += 10
    }
    Assert(lst[0] == 10 && lst[9] == 19)

    // 2. Map.IterMut
    var mp := Map[int, int].New(a)
    for i in 1..6 {
        try mp.Set(i, i * 10)
    }
    for e in mp.IterMut() {
        *e.value += *e.key
    }
    Assert(*mp.Get(&5).Must() == 55)

    // 3. BTree.IterMut and RangeMut
    var bt := coll.BTree[int, int].New(a)
    for i in 0..20 {
        try bt.Set(i, i)
    }
    for e in bt.IterMut() {
        *e.value += 100
    }
    lo := 5
    hi := 10
    for e in bt.RangeMut(&lo, &hi) {
        *e.value *= 2
    }
    Assert(*bt.Get(&4).Must() == 104 && *bt.Get(&5).Must() == 210 && *bt.Get(&9).Must() == 218 && *bt.Get(&10).Must() == 110)

    // 4. Pool.IterMut and HeapPool.IterMut
    var pool := mem.Pool[Item].New(a)
    h1 := try pool.Add(Item(k: 1, v: 2))
    h2 := try pool.Add(Item(k: 3, v: 4))
    _ = pool.Free(h1)
    for e in pool.IterMut() {
        e.value.v += e.value.k
    }
    Assert(pool.Get(h2).Must().v == 7)

    var hp := mem.HeapPool[Item].New(h)
    defer hp.Free(h)
    hh1 := try hp.Add(h, Item(k: 10, v: 20))
    for e in hp.IterMut() {
        e.value.v *= 3
    }
    Assert(hp.Get(hh1).Must().v == 60)

    // 5. SmallList.IterMut and HeapSmallList.IterMut (inline and spilled)
    var sl := coll.SmallList[int, 4].New(a)
    for i in 0..8 {
        try sl.Push(i)
    }
    for x in sl.IterMut() {
        *x += 1
    }
    Assert(*sl.Get(0).Must() == 1 && *sl.Get(7).Must() == 8)

    var hsl := coll.HeapSmallList[int, 2].New(h)
    defer hsl.Free(h)
    try hsl.Push(h, 3)
    try hsl.Push(h, 4)
    try hsl.Push(h, 5)
    for x in hsl.IterMut() {
        *x *= 10
    }
    Assert(*hsl.Get(2).Must() == 50)
}
`
	for _, flags := range [][]string{nil, {"--release"}} {
		name := "dev"
		if flags != nil {
			name = "release"
		}
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			out := collRun(t, src, flags...)
			if out != "" {
				t.Fatalf("unexpected output:\n%s", out)
			}
		})
	}
}

func TestStdCollAudit_IterMutBorrowNegative(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name string
		src  string
		want string
	}{
		{
			name: "list-push-in-itermut",
			src: `F(a: &Arena): OutOfMemory!void {
    var l := List[int].New(a)
    try l.Push(1)
    var it := l.IterMut()
    if e := it.Next() {
        *e += 1
        try l.Push(99)
        _ = it.Next()
    }
}
`,
			want: "E0501",
		},
		{
			name: "list-push-while-yielded-mut-live",
			src: `TakeFirst(l: mut List[int]): ?mut int from l {
    var it := l.IterMut()
    return it.Next()
}
F(a: &Arena): OutOfMemory!void {
    var l := List[int].New(a)
    try l.Push(1)
    if v := TakeFirst(mut l) {
        try l.Push(42)
        *v += 1
    }
}
`,
			want: "E0501",
		},
		{
			name: "map-remove-in-itermut",
			src: `F(a: &Arena): OutOfMemory!void {
    var m := Map[int, int].New(a)
    try m.Set(1, 2)
    var it := m.IterMut()
    if e := it.Next() {
        *e.value += 1
        k := 1
        _ = m.Remove(&k)
        _ = it.Next()
    }
}
`,
			want: "E0501",
		},
		{
			name: "map-set-while-yielded-mut-live",
			src: `TakeFirstMap(m: mut Map[int, int]): ?mut int from m {
    var it := m.IterMut()
    if e := it.Next() {
        return some(e.value)
    }
    return none
}
F(a: &Arena): OutOfMemory!void {
    var m := Map[int, int].New(a)
    try m.Set(1, 2)
    if v := TakeFirstMap(mut m) {
        try m.Set(7, 8)
        *v += 1
    }
}
`,
			want: "E0501",
		},
		{
			name: "btree-set-in-itermut",
			src: `import std.coll
F(a: &Arena): OutOfMemory!void {
    var bt := coll.BTree[int, int].New(a)
    try bt.Set(1, 2)
    var it := bt.IterMut()
    if e := it.Next() {
        *e.value += 1
        try bt.Set(9, 9)
        _ = it.Next()
    }
}
`,
			want: "E0501",
		},
		{
			name: "btree-remove-while-yielded-mut-live",
			src: `import std.coll
TakeFirstBTree(bt: mut coll.BTree[int, int]): ?mut int from bt {
    var it := bt.IterMut()
    if e := it.Next() {
        return some(e.value)
    }
    return none
}
F(a: &Arena): OutOfMemory!void {
    var bt := coll.BTree[int, int].New(a)
    try bt.Set(1, 2)
    if v := TakeFirstBTree(mut bt) {
        k := 1
        _ = bt.Remove(&k)
        *v += 1
    }
}
`,
			want: "E0501",
		},
		{
			name: "pool-free-in-itermut",
			src: `import std.mem
F(a: &Arena): OutOfMemory!void {
    var p := mem.Pool[int].New(a)
    _ = try p.Add(1)
    var it := p.IterMut()
    if e := it.Next() {
        *e.value += 1
        _ = p.Free(e.handle)
        _ = it.Next()
    }
}
`,
			want: "E0501",
		},
		{
			name: "heappool-remove-while-yielded-mut-live",
			src: `import std.mem
TakeFirstHp(p: mut mem.HeapPool[int]): ?(h: mem.Handle[int], v: mut int) from p {
    var it := p.IterMut()
    if e := it.Next() {
        return some((h: e.handle, v: e.value))
    }
    return none
}
F(a: &Alloc): OutOfMemory!void {
    var p := mem.HeapPool[int].New(a)
    _ = try p.Add(a, 1)
    if got := TakeFirstHp(mut p) {
        _ = p.Remove(got.h)
        *got.v += 1
    }
    p.Free(a)
}
`,
			want: "E0501",
		},
		{
			name: "heappool-free-while-itermut-live",
			src: `import std.mem
F(a: &Alloc, p: mem.HeapPool[int]) {
    var q := p
    var it := q.IterMut()
    if e := it.Next() {
        *e.value += 1
        q.Free(a)
        _ = it.Next()
    } else {
        q.Free(a)
    }
}
`,
			want: "E0501",
		},
		{
			name: "smalllist-push-in-itermut",
			src: `import std.coll
F(a: &Arena): OutOfMemory!void {
    var s := coll.SmallList[int, 4].New(a)
    try s.Push(1)
    var it := s.IterMut()
    if v := it.Next() {
        *v += 1
        try s.Push(1)
        _ = it.Next()
    }
}
`,
			want: "E0501",
		},
		{
			name: "smalllist-push-while-yielded-mut-live",
			src: `import std.coll
TakeFirstSl(s: mut coll.SmallList[int, 4]): ?mut int from s {
    var it := s.IterMut()
    return it.Next()
}
F(a: &Arena): OutOfMemory!void {
    var s := coll.SmallList[int, 4].New(a)
    try s.Push(1)
    if v := TakeFirstSl(mut s) {
        try s.Push(1)
        *v += 1
    }
}
`,
			want: "E0501",
		},
	}

	for _, tc := range cases {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			out, status := dynCheck(t, tc.src)
			if status == 0 {
				t.Fatalf("expected compile rejection %s, got pass", tc.want)
			}
			if !strings.Contains(out, tc.want) && !strings.Contains(out, "E0503") {
				t.Fatalf("want %s (or E0503) in diagnostics, got:\n%s", tc.want, out)
			}
		})
	}
}

func TestStdCollAudit_HeapPoolLinearNoLeak(t *testing.T) {
	t.Parallel()
	bad := `import std.mem

linear struct Token {
    id: int
}

Bad(a: &Alloc, p: mem.HeapPool[Token]) {
    p.Free(a)
}
`
	out, status := dynCheck(t, bad)
	if status == 0 || !strings.Contains(out, "E0701") {
		t.Fatalf("expected E0701 for HeapPool[Linear].Free, status=%d\n%s", status, out)
	}

	good := `import std.mem

linear struct LinBox {
    id: int
    box: Box[int]
}

ReleaseBox(lb: LinBox, a: &Alloc) {
    LinBox(id: _, box) := lb
    box.Free(a)
}

export Main(sys: &System): OutOfMemory!void {
    var cnt := mem.Counting.New(sys.heap.Alloc())
    a := cnt.Alloc()
    var p := mem.HeapPool[LinBox].New(a)
    onerr p.FreeEach(a, fn(v: LinBox) { ReleaseBox(v, a) })
    for i in 0..40 {
        b := try Box[int].New(a, i * 3)
        lb := LinBox(id: i, box: b)
        _ = p.Add(a, lb) else {
            ReleaseBox(lb, a)
            fail OutOfMemory
        }
    }
    var removed := p.SweepWith(
        fn(h: mem.Handle[LinBox], v: &LinBox): bool { return v.id % 2 == 0 },
        fn(v: LinBox) { ReleaseBox(v, a) },
    )
    Assert(removed == 20 && p.Len() == 20)
    p.FreeEach(a, fn(v: LinBox) { ReleaseBox(v, a) })
    Assert(cnt.Bytes() == 0 && cnt.Peak() > 0)
}
`
	for _, flags := range [][]string{nil, {"--release"}} {
		name := "dev"
		if flags != nil {
			name = "release"
		}
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			out := collRun(t, good, flags...)
			if out != "" {
				t.Fatalf("unexpected output:\n%s", out)
			}
		})
	}
}

func TestStdCollAudit_SmallListAlignZstMoveEval(t *testing.T) {
	t.Parallel()
	src := `import std.coll

struct A1 {
    b: u8
}

struct A2 {
    x: u16
}

struct A4 {
    x: u32
}

struct A8 {
    x: u64
}

align(16) struct A16 {
    lo: u64
    hi: u64
}

struct Zst {
}

CheckSmallA1(a: &Arena): bool {
    var s := coll.SmallList[A1, 4].New(a)
    for i in 0..10 { s.Push(A1(b: Trunc[u8](i))).Must() }
    s2 := s
    if s2.Len() != 10 { return false }
    for i in 0..10 {
        if Cast[int](s2.Get(i).Must().b) != i { return false }
    }
    var im := coll.SmallList[A1, 4].New(a)
    im.Push(A1(b: 77)).Must()
    im.Push(A1(b: 88)).Must()
    var im2 := im
    if im2.AsSlice().Len() != 2 || Cast[int](im2.Get(0).Must().b) != 77 || Cast[int](im2.Get(1).Must().b) != 88 { return false }
    im2.Set(0, A1(b: 111))
    if Cast[int](im2.Get(0).Must().b) != 111 { return false }
    for i in 0..5 { im2.Push(A1(b: Trunc[u8](i))).Must() }
    var im3 := im2
    return im3.IsSpilled() && im3.Len() == 7 && Cast[int](im3.Get(0).Must().b) == 111
}

CheckSmallA2(a: &Arena): bool {
    var s := coll.SmallList[A2, 4].New(a)
    for i in 0..10 { s.Push(A2(x: Trunc[u16](i))).Must() }
    s2 := s
    if s2.Len() != 10 { return false }
    for i in 0..10 {
        if Cast[int](s2.Get(i).Must().x) != i { return false }
    }
    return true
}

CheckSmallA4(a: &Arena): bool {
    var s := coll.SmallList[A4, 4].New(a)
    for i in 0..10 { s.Push(A4(x: Trunc[u32](i))).Must() }
    s2 := s
    if s2.Len() != 10 { return false }
    for i in 0..10 {
        if Cast[int](s2.Get(i).Must().x) != i { return false }
    }
    return true
}

CheckSmallA8(a: &Arena): bool {
    var s := coll.SmallList[A8, 0].New(a)
    for i in 0..5 { s.Push(A8(x: Cast[u64](i))).Must() }
    s2 := s
    if !s2.IsSpilled() || s2.Len() != 5 { return false }
    for i in 0..5 {
        if Cast[int](s2.Get(i).Must().x) != i { return false }
    }
    var s8 := coll.SmallList[A8, 4].New(a)
    for i in 0..10 { s8.Push(A8(x: Cast[u64](i))).Must() }
    s8m := s8
    if s8m.Len() != 10 { return false }
    for i in 0..10 {
        if Cast[int](s8m.Get(i).Must().x) != i { return false }
    }
    return true
}

CheckSmallA16[const N: int](a: &Arena, hi_tag: u64): bool {
    var s := coll.SmallList[A16, N].New(a)
    for i in 0..10 { s.Push(A16(lo: Cast[u64](i), hi: hi_tag)).Must() }
    s2 := s
    if s2.Len() != 10 || !s2.IsSpilled() { return false }
    for i in 0..10 {
        p := s2.Get(i).Must()
        if Cast[int](p.lo) != i || p.hi != hi_tag { return false }
    }
    var im := coll.SmallList[A16, N].New(a)
    if N >= 1 { im.Push(A16(lo: 77, hi: hi_tag)).Must() }
    if N >= 2 { im.Push(A16(lo: 88, hi: hi_tag)).Must() }
    var im2 := im
    if N >= 1 {
        if im2.AsSlice().Len() < 1 || im2.Get(0).Must().lo != 77 || im2.Get(0).Must().hi != hi_tag { return false }
        im2.Set(0, A16(lo: 111, hi: hi_tag))
        if im2.Get(0).Must().lo != 111 { return false }
    }
    if N >= 2 && im2.Get(1).Must().lo != 88 { return false }
    for i in 0..5 { im2.Push(A16(lo: Cast[u64](i), hi: hi_tag)).Must() }
    var im3 := im2
    want := if N >= 2 { 7 } else if N == 1 { 6 } else { 5 }
    return im3.IsSpilled() && im3.Len() == want
}

RunAllEval(a: &Arena): int {
    var ok := AlignOf[A1]() == 1 && AlignOf[A2]() == 2 && AlignOf[A4]() == 4 && AlignOf[A8]() == 8 && AlignOf[A16]() == 16 && SizeOf[Zst]() == 0
    ok = ok && CheckSmallA1(a) && CheckSmallA2(a) && CheckSmallA4(a) && CheckSmallA8(a)
    ok = ok && CheckSmallA16[4](a, 1) && CheckSmallA16[1](a, 2) && CheckSmallA16[0](a, 3)

    var z0 := coll.SmallList[Zst, 0].New(a)
    for _ in 0..5 { z0.Push(Zst()).Must() }
    var z0b := z0
    ok = ok && z0b.Len() == 5

    var z1 := coll.SmallList[Zst, 1].New(a)
    z1.Push(Zst()).Must()
    var z1b := z1
    z1b.Push(Zst()).Must()
    ok = ok && z1b.Len() == 2

    var z4 := coll.SmallList[Zst, 4].New(a)
    for _ in 0..4 { z4.Push(Zst()).Must() }
    var z4b := z4
    ok = ok && !z4b.IsSpilled() && z4b.Len() == 4
    return if ok { 1 } else { 0 }
}

const EvalRes = RunAllEval(EvalArena()) fuel 200_000_000

export Main(sys: &System): OutOfMemory!void {
    Assert(EvalRes == 1)
    Assert(RunAllEval(sys.arena) == 1)
    h := sys.heap.Alloc()
    var s16 := coll.SmallList[A16, 2].New(sys.arena)
    s16.Push(A16(lo: 11, hi: 22)).Must()
    var s16m := s16
    Assert(!s16m.IsSpilled() && s16m.Get(0).Must().hi == 22)
    s16m.Push(A16(lo: 33, hi: 44)).Must()
    s16m.Push(A16(lo: 55, hi: 66)).Must()
    Assert(s16m.IsSpilled() && s16m.Get(2).Must().lo == 55)

    var h16 := coll.HeapSmallList[A16, 1].New(h)
    h16.Push(h, A16(lo: 1, hi: 2)).Must()
    var h16m := h16
    Assert(!h16m.IsSpilled() && h16m.Get(0).Must().lo == 1)
    h16m.Push(h, A16(lo: 3, hi: 4)).Must()
    var h16m2 := h16m
    Assert(h16m2.IsSpilled() && h16m2.Get(1).Must().lo == 3 && h16m2.Get(1).Must().hi == 4)
    h16m2.Free(h)

    var hz := coll.HeapSmallList[Zst, 0].New(h)
    hz.Push(h, Zst()).Must()
    var hzm := hz
    Assert(hzm.Len() == 1)
    hzm.Free(h)
}
`
	for _, flags := range [][]string{nil, {"--release"}} {
		name := "dev"
		if flags != nil {
			name = "release"
		}
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			out := collRun(t, src, flags...)
			if out != "" {
				t.Fatalf("unexpected output:\n%s", out)
			}
		})
	}
}

func TestStdCollAudit_SmallListExtendLinearRejectsE0701(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name string
		src  string
	}{
		{
			name: "HeapSmallList",
			src: `import std.coll

linear struct Lin {
    id: int
}

Burn(l: Lin) {
    Lin(id: _) := l
}

export Main(sys: &System) {
    h := sys.heap.Alloc()
    var hsl := coll.HeapSmallList[Lin, 4].New(h)
    arr: [1]Lin = [Lin(id: 7)]
    _ = hsl.Extend(h, arr[..])
    hsl.FreeEach(h, Burn)
    [l0] := arr
    Burn(l0)
}
`,
		},
		{
			name: "SmallList",
			src: `import std.coll

linear struct Lin {
    id: int
}

Burn(l: Lin) {
    Lin(id: _) := l
}

export Main(sys: &System) {
    var sl := coll.SmallList[Lin, 4].New(sys.arena)
    arr: [1]Lin = [Lin(id: 7)]
    _ = sl.Extend(arr[..])
    [l0] := arr
    Burn(l0)
}
`,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			out, status := dynCheck(t, tc.src)
			if status == 0 || !strings.Contains(out, "E0701") {
				t.Fatalf("%s: expected E0701 for linear Extend, status=%d\n%s", tc.name, status, out)
			}
		})
	}
}

func TestStdCollAudit_Differential1000(t *testing.T) {
	t.Parallel()
	src := `import std.coll
import std.mem

StepRng(s: mut u64): u64 {
    var z := *s +% 0x9E3779B97F4A7C15
    *s = z
    z = (z ^ (z >> 30)) *% 0xBF58476D1CE4E5B9
    z = (z ^ (z >> 27)) *% 0x94D049BB133111EB
    return z ^ (z >> 31)
}

RunSmallListCase(a: &Arena, seed: u64): bool {
    var rng := seed
    var sl := coll.SmallList[int, 4].New(a)
    var ref := List[int].New(a)
    steps := 20 + Cast[int](StepRng(mut rng) % 24)
    for _ in 0..steps {
        op := StepRng(mut rng) % 6
        if op <= 1 || sl.Len() == 0 {
            v := Cast[int](StepRng(mut rng) & 0x7FFF)
            sl.Push(v).Must()
            ref.Push(v).Must()
        } else if op == 2 {
            a0 := sl.Pop().Must()
            b0 := ref.Pop().Must()
            if a0 != b0 { return false }
        } else if op == 3 {
            idx := Cast[int](StepRng(mut rng) % Cast[u64](sl.Len() + 1))
            v := Cast[int](StepRng(mut rng) & 0x7FFF)
            sl.Insert(idx, v).Must()
            ref.Insert(idx, v).Must()
        } else if op == 4 {
            idx := Cast[int](StepRng(mut rng) % Cast[u64](sl.Len()))
            if sl.Remove(idx) != ref.Remove(idx) { return false }
        } else {
            idx := Cast[int](StepRng(mut rng) % Cast[u64](sl.Len()))
            v := Cast[int](StepRng(mut rng) & 0x7FFF)
            sl.Set(idx, v)
            ref[idx] = v
        }
    }
    if sl.Len() != ref.Len() { return false }
    for i in 0..sl.Len() {
        if *sl.Get(i).Must() != ref[i] { return false }
    }
    return true
}

RunBitsetCase(a: &Alloc, arena: &Arena, seed: u64): bool {
    var rng := seed
    nbits := 1 + Cast[int](StepRng(mut rng) % 260)
    var bs := coll.HeapBitset.New(a)
    defer bs.Free(a)
    bs.Resize(a, nbits).Must()
    bools := arena.Slice[bool](nbits).Must()
    var other := coll.HeapBitset.New(a)
    defer other.Free(a)
    other.Resize(a, nbits).Must()
    obools := arena.Slice[bool](nbits).Must()

    for _ in 0..40 {
        idx := Cast[int](StepRng(mut rng) % Cast[u64](nbits))
        op := StepRng(mut rng) % 5
        if op <= 1 {
            bs.Set(a, idx).Must()
            bools[idx] = true
        } else if op == 2 {
            bs.Remove(idx)
            bools[idx] = false
        } else if op == 3 {
            other.Set(a, idx).Must()
            obools[idx] = true
        } else {
            other.Remove(idx)
            obools[idx] = false
        }
    }
    if (seed & 1) == 0 {
        bs.Union(a, &other).Must()
        for i in 0..nbits { bools[i] = bools[i] || obools[i] }
    } else {
        bs.Intersect(&other)
        for i in 0..nbits { bools[i] = bools[i] && obools[i] }
    }
    var cnt := 0
    for i in 0..nbits {
        if bs.Has(i) != bools[i] { return false }
        if bools[i] { cnt += 1 }
    }
    if bs.Count() != cnt { return false }
    var iter_cnt := 0
    for bidx in bs.IterOnes() {
        if !bools[bidx] { return false }
        iter_cnt += 1
    }
    return iter_cnt == cnt
}

RunHeapPoolCase(a: &Alloc, arena: &Arena, seed: u64): bool {
    var rng := seed
    var pool := mem.HeapPool[int].New(a)
    defer pool.Free(a)
    var live := List[mem.Handle[int]].New(arena)
    var ref := Map[mem.Handle[int], int].New(arena)
    for _ in 0..35 {
        op := StepRng(mut rng) % 5
        if op <= 1 || live.Len() == 0 {
            v := Cast[int](StepRng(mut rng) & 0x7FFF)
            h := pool.Add(a, v).Must()
            live.Push(h).Must()
            ref.Set(h, v).Must()
        } else if op == 2 {
            idx := Cast[int](StepRng(mut rng) % Cast[u64](live.Len()))
            h := live[idx]
            got := pool.Get(h)
            mg := ref.Get(&h)
            if got.IsSome() != mg.IsSome() { return false }
            if g := got { if *g != *mg.Must() { return false } }
        } else if op == 3 {
            idx := Cast[int](StepRng(mut rng) % Cast[u64](live.Len()))
            h := live[idx]
            v := Cast[int](StepRng(mut rng) & 0x7FFF)
            if gp := pool.GetMut(h) {
                *gp = v
                ref.Set(h, v).Must()
            }
        } else {
            idx := Cast[int](StepRng(mut rng) % Cast[u64](live.Len()))
            h := live.Remove(idx)
            if pool.Take(h).Must() != ref.Remove(&h).Must() { return false }
        }
    }
    if pool.Len() != ref.Len() { return false }
    for e in pool.Iter() {
        if *e.value != *ref.Get(&e.handle).Must() { return false }
    }
    return true
}

RunAll1000Eval(a: &Arena): int {
    for i in 0..1000 {
        var sub := a.Sub().Must()
        defer sub.Free()
        if !RunSmallListCase(&sub, Cast[u64](i + 1)) {
            return -(i + 1)
        }
    }
    return 1000
}

const EvalDiffRes = RunAll1000Eval(EvalArena()) fuel 800_000_000

export Main(sys: &System): OutOfMemory!void {
    Assert(EvalDiffRes == 1000)
    h := sys.heap.Alloc()
    for i in 0..1000 {
        var sub := try sys.arena.Sub()
        defer sub.Free()
        seed := Cast[u64](i + 1001)
        Assert(RunSmallListCase(&sub, seed))
        Assert(RunBitsetCase(h, &sub, seed))
        Assert(RunHeapPoolCase(h, &sub, seed))
    }
}
`
	out := collRun(t, src, "--release")
	if out != "" {
		t.Fatalf("unexpected output:\n%s", out)
	}
}
