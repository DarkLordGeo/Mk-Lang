// Why: end-to-end verification in driver ensures parser, resolver, type/flow
// checker, and borrow pass work together on symmetric `into`, shallow read
// untainting, loop-store Arena.Dup, and Freeze R16 generic bounds.
//
// What: driver integration tests covering multi-destination and pathed `into`
// (including caller field isolation and E0507/E0604 rejections), shallow Plain
// and static-literal untainting plus loop Arena.Dup, and Freeze R16 checks.
//
// How: checks full Mk programs via checkText and asserts clean builds or exact
// diagnostic codes.

package driver

import (
	"slices"
	"strings"
	"testing"
)

func resultCodes(r Result) []string {
	var out []string
	for _, e := range r.Report.Diags {
		out = append(out, e.Diag.Code.String())
	}
	return out
}

func TestIntoMultiAndPathEndToEnd(t *testing.T) {
	t.Parallel()

	t.Run("multi_pathed_and_sibling_isolation_clean", func(t *testing.T) {
		const src = `export struct State {
    export r: &i32
}

export struct Sub {
    export st: State
}

export struct Ctx {
    export st: State
    export other: State
    export sub: Sub
}

export PutBoth(x: &i32 into a, b, a: mut State, b: mut State) {
    a.r = x
    b.r = x
}

export PutPathed(x: &i32 into c.st, c: mut Ctx) {
    c.st.r = x
}

export PutNested(x: &i32 into c.sub.st, c: mut Ctx) {
    c.sub.st.r = x
}

export CopyStorePath(q: &State, c: mut Ctx) *q into c.st {
    c.st.r = q.r
}

export struct RefStore {
    export p: &i32
}

export RefStore.PutBoth(self into a, b, a: &Cell[?&i32], b: &Cell[?&i32]) {
    a.Store(some(self.p))
    b.Store(some(self.p))
}

export CallerSiblingFieldIsolated(cond: bool) {
    long: i32 = 1
    var c := Ctx(
        st: State(r: &long),
        other: State(r: &long),
        sub: Sub(st: State(r: &long)),
    )
    if cond {
        short: i32 = 2
        PutPathed(&short, mut c)
        c.st = State(r: &long)
    }
    _ = c.other.r
    _ = c.st.r
}
`
		r := checkText(t, src)
		if len(r.Report.Diags) != 0 {
			t.Fatalf("unexpected diagnostics:\n%s", diagLines(r))
		}
	})

	t.Run("caller_multi_pathed_keeps_unoverwritten_sibling_tainted", func(t *testing.T) {
		const src = `struct State {
    r: &i32
}

struct Ctx {
    st: State
    other: State
}

PutBoth(x: &i32 into c.st, c.other, c: mut Ctx) {
    c.st.r = x
    c.other.r = x
}

export Caller(cond: bool): i32 {
    long: i32 = 1
    var c := Ctx(st: State(r: &long), other: State(r: &long))
    if cond {
        short: i32 = 2
        PutBoth(&short, mut c)
        c.st = State(r: &long)
    }
    return *c.other.r
}
`
		r := checkText(t, src)
		if got := resultCodes(r); !slices.Equal(got, []string{"E0505"}) {
			t.Fatalf("got %v, want [E0505]:\n%s", got, diagLines(r))
		}
	})

	t.Run("callee_wrong_sibling_field_E0604", func(t *testing.T) {
		const src = `export struct State {
    export r: &i32
}

export struct Ctx {
    export st: State
    export other: State
}

export BadPut(x: &i32 into c.st, c: mut Ctx) {
    c.other.r = x
}
`
		r := checkText(t, src)
		if got := resultCodes(r); !slices.Equal(got, []string{"E0604"}) {
			t.Fatalf("got %v, want [E0604]:\n%s", got, diagLines(r))
		}
	})

	t.Run("shared_root_into_mut_field_E0507", func(t *testing.T) {
		const src = `export struct State {
    export r: &i32
}

export struct Ctx {
    export mst: mut State
}

export BadMutBehindShared(x: &i32 into c.mst, c: &Ctx) {
    _ = x
    _ = c
}
`
		r := checkText(t, src)
		if got := resultCodes(r); !slices.Equal(got, []string{"E0507"}) {
			t.Fatalf("got %v, want [E0507]:\n%s", got, diagLines(r))
		}
	})
}

func TestUntaintPlainStaticAndLoopDupEndToEnd(t *testing.T) {
	t.Parallel()
	const src = `export struct Holder {
    export tag: str
    export scratch_list: List[int]
}

export view struct ScratchView {
    export label: str
    export n: int
    export buf: List[u8]
}

export enum Node {
    Text(s: str)
    Num(n: int)
}

export CopyPlainStrict(heap: &Heap): OutOfMemory!int {
    var scratch := try Arena.New(heap)
    defer scratch.Free()
    var xs := List[int].New(&scratch)
    try xs.Push(42)
    return xs[0]
}

export CopyBytesStrict(out_a: &Arena, heap: &Heap): OutOfMemory!List[u8] from out_a {
    var scratch := try Arena.New(heap)
    defer scratch.Free()
    var xs := List[u8].New(&scratch)
    try xs.Push(1)
    var out := List[u8].New(out_a)
    for i in 0..xs.Len() {
        b := xs[i]
        try out.Push(b)
    }
    return out
}

export ReadOptionalSplitStatic(heap: &Heap): OutOfMemory!str {
    var scratch := try Arena.New(heap)
    defer scratch.Free()
    var l := List[int].New(&scratch)
    try l.Push(1)
    var mh: ?Holder = some(Holder(tag: "literal", scratch_list: l))
    rm := &mh
    return match rm {
        some(h) { h.tag }
        none { "empty" }
    }
}

export ReadViewPlainAndStatic(heap: &Heap): OutOfMemory!(n: int, tag: str) {
    var scratch := try Arena.New(heap)
    defer scratch.Free()
    var b := List[u8].New(&scratch)
    try b.Push(1)
    v := ScratchView(label: "static", n: 7, buf: b)
    rv := &v
    return (n: rv.n, tag: rv.label)
}

DupLoopFromScratch(out_a: &Arena, nodes: &List[Node]): OutOfMemory!List[str] from out_a {
    var out := List[str].New(out_a)
    for n in nodes {
        match n {
            .Text(s) {
                try out.Push(try out_a.Dup(s))
            }
            _ {}
        }
    }
    return out
}

export DecodeViaScratchLoop(out_a: &Arena, heap: &Heap): OutOfMemory!List[str] from out_a {
    var scratch := try Arena.New(heap)
    defer scratch.Free()
    var nodes := List[Node].New(&scratch)
    try nodes.Push(Node.Text(s: "alpha"))
    try nodes.Push(Node.Num(n: 9))
    return try DupLoopFromScratch(out_a, &nodes)
}
`
	r := checkText(t, src)
	if len(r.Report.Diags) != 0 {
		t.Fatalf("unexpected diagnostics:\n%s", diagLines(r))
	}
}

func TestFreezeR16EndToEnd(t *testing.T) {
	t.Parallel()

	t.Run("higher_order_freeze_generics_clean", func(t *testing.T) {
		const src = `export struct Config {
    export max_conns: int
    export tag: str
}

export Apply[T, U: Freeze](x: &T, f: fn(&T): U): U from x {
    return f(x)
}

export OrElse[T: Freeze](v: ?T, f: fn(): T): T from v {
    return match v {
        some(x) { x }
        none { f() }
    }
}

export ServeWith[C: Freeze](ctx: &C, handler: fn(&C): void) {
    handler(ctx)
}

export Inc(x: &i32): i32 {
    return *x + 1
}

const FallbackVal: i32 = 10

export Fallback(): &i32 {
    return &FallbackVal
}

export Handle(c: &Config) {
    _ = c.max_conns
}

export UseGenerics(cond: bool): i32 {
    a: i32 = 5
    b := Apply[i32, i32](&a, Inc)
    opt: ?&i32 = if cond { some(&a) } else { none }
    p := OrElse[&i32](opt, Fallback)
    cfg := Config(max_conns: 8, tag: "ok")
    ServeWith[Config](&cfg, Handle)
    return b + *p
}
`
		r := checkText(t, src)
		if len(r.Report.Diags) != 0 {
			t.Fatalf("unexpected diagnostics:\n%s", diagLines(r))
		}
	})

	t.Run("rejects_interior_mutable_and_nested_mutex_with_E0701", func(t *testing.T) {
		const src = `export var G: Mutex[?&i32] = Mutex.New(none)

GetGlobal(x: &i32): &Mutex[?&i32] {
    _ = x
    return &G
}

export Apply[T, U: Freeze](f: fn(&T): U, x: &T): U from x {
    return f(x)
}

export OrElse[T: Freeze](v: ?T, f: fn(): T): T from v {
    return match v {
        some(x) { x }
        none { f() }
    }
}

export ServeWith[C: Freeze](ctx: C, handler: fn(&C): void) {
    handler(&ctx)
}

export struct BoxCell {
    export c: Cell[&i32]
}

export Witness(io: Io) {
    a: i32 = 1
    r := Apply[i32, &Mutex[?&i32]](GetGlobal, &a)
    var local: i32 = 42
    var g := r.Lock(io.NoCancel()) else { return }
    *g.Mut() = some(&local)
    g.Unlock()
}

export BadCell(x: Cell[i32]): Cell[i32] {
    return OrElse[Cell[i32]](some(x), fn(): Cell[i32] { return Cell.New(1) })
}

export BadArena(a: Arena) {
    ServeWith[Arena](a, fn(p: &Arena) { _ = p })
}

export BadBoxCell(b: BoxCell) {
    ServeWith[BoxCell](b, fn(p: &BoxCell) { _ = p })
}
`
		r := checkText(t, src)
		e0701 := 0
		for _, e := range r.Report.Diags {
			if e.Diag.Code.String() == "E0701" && strings.Contains(e.Diag.Message, "Freeze") {
				e0701++
			}
		}
		if e0701 != 4 {
			t.Fatalf("want 4 Freeze E0701 errors, got %d:\n%s", e0701, diagLines(r))
		}
	})
}
