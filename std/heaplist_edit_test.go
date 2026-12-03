// Why: a heap list is cut short or loses an element out of order as often
// as an arena list, and its elements may be linear, which no cut may drop.
// What: TestHeapListEdit_Program and TestHeapListEdit_Panics.
// How: one program removes elements with SwapRemove and cuts the list with
// Truncate, on ints, u64s, a struct and boxes, through a generic helper,
// and compares the lines with a compile-time run of the same code, in dev,
// --release and with the native backend; the panics are their own
// programs.

package std

import (
	"strings"
	"testing"
)

// heapListEditProgram prints what SwapRemove and Truncate leave. Edit is
// generic, so each element type is its own instance.
const heapListEditProgram = `struct P {
    a: u8
    b: i64
}

// Edit swap-removes index 0, the last index and index 2 of a list of eight,
// then cuts it to 10 (no change), its length (no change), 3 and 0, and
// pushes extra.
Edit[T: Format + Plain](h: &Alloc, w: mut Writer, l: mut HeapList[T], extra: T into l): OutOfMemory|WriteError!void {
    r0 := l.SwapRemove(0)
    r7 := l.SwapRemove(l.Len() - 1)
    r2 := l.SwapRemove(2)
    l1 := l.Items()
    try Print(w, "swap {r0} {r7} {r2} {l1}\n", (r0, r7, r2, l1))
    l.Truncate(10)
    la := l.Len()
    l.Truncate(l.Len())
    lb := l.Len()
    l.Truncate(3)
    l2 := l.Items()
    try Print(w, "truncate {la} {lb} {l2}\n", (la, lb, l2))
    l.Truncate(0)
    lz := l.Len()
    try l.Push(h, extra)
    l3 := l.Items()
    try Print(w, "refill {lz} {l3}\n", (lz, l3))
}

// Boxes swap-removes linear elements, which SwapRemove returns, and
// truncates at or above the length, which drops nothing.
Boxes(h: &Alloc, w: mut Writer): OutOfMemory|WriteError!void {
    var l := HeapList[Box[int]].New(h)
    defer l.Free(h)
    for i in 0..5 {
        b := try Box[int].New(h, i)
        l.Push(h, b) else {
            b.Free(h)
            fail OutOfMemory
        }
    }
    b := l.SwapRemove(1)
    v := b.Take(h)
    l.Truncate(4)
    l.Truncate(9)
    last := *l.Items()[1].Ref()
    n := l.Len()
    one := l.SwapRemove(0)
    o := one.Take(h)
    m := l.Len()
    try Print(w, "boxes {v} {last} {n} {o} {m}\n", (v, last, n, o, m))
    var s := HeapList[int].New(h)
    defer s.Free(h)
    try s.Push(h, 9)
    only := s.SwapRemove(0)
    sn := s.Len()
    try Print(w, "only {only} {sn}\n", (only, sn))
}

Pair(i: int): P {
    return P(a: Trunc[u8](i), b: -i64(i))
}

// Run prints every case to w, with lists on h.
Run(h: &Alloc, w: mut Writer): OutOfMemory|WriteError!void {
    var li := HeapList[int].New(h)
    defer li.Free(h)
    var lu := HeapList[u64].New(h)
    defer lu.Free(h)
    for i in 0..8 {
        try li.Push(h, i)
        try lu.Push(h, Cast[u64](i) * 1000)
    }
    try Edit(h, w, mut li, 42)
    try Edit(h, w, mut lu, 42000)
    var pl := HeapList[P].New(h)
    defer pl.Free(h)
    for i in 0..4 {
        try pl.Push(h, Pair(i))
    }
    p := pl.SwapRemove(0)
    pl.Truncate(2)
    pa := p.a
    pb := pl.Items()[0].b
    pn := pl.Len()
    try Print(w, "struct {pa} {pb} {pn}\n", (pa, pb, pn))
    try Boxes(h, w)
}
`

// heapListEditMain prints Run's lines and whether a compile-time run of
// Run into a Text printed the same.
const heapListEditMain = `
Report(a: &Arena): OutOfMemory|WriteError!str from a {
    var t := Text.New(a)
    var w := t.Writer()
    try Run(a.Alloc(), mut w)
    return t.Done()
}

const R = Report(EvalArena()).Must()

export Main(sys: &System): OutOfMemory|WriteError!void {
    var out := sys.Stdout()
    r := try Report(sys.arena)
    same := r == R
    try Print(mut out, "{r}compile time {same}\n", (r, same))
    try out.Flush()
}
`

// heapListEditNativeMain prints Run's lines straight to stdout, with lists
// on the heap: the native backend stops with an internal error (no
// instance of std.core.InertOpen) on a program that has a Text writer
// next to HeapList instances, so that build leaves the compile-time
// comparison to the other two.
const heapListEditNativeMain = `
export Main(sys: &System): OutOfMemory|WriteError!void {
    var out := sys.Stdout()
    try Run(sys.heap.Alloc(), mut out)
    try out.Flush()
}
`

// heapListEditWant: from 0..8, SwapRemove(0) returns 0 and moves 7 to the
// front, SwapRemove of the last returns 6, SwapRemove(2) returns 2 and
// moves 5 there.
const heapListEditWant = `swap 0 6 2 [7, 1, 5, 3, 4]
truncate 5 5 [7, 1, 5]
refill 0 [42]
swap 0 6000 2000 [7000, 1000, 5000, 3000, 4000]
truncate 5 5 [7000, 1000, 5000]
refill 0 [42000]
struct 0 -3 2
boxes 1 4 4 0 3
only 9 0
`

// TestHeapListEdit_Program: SwapRemove and Truncate in a dev build, in
// --release and with the native backend, and at compile time.
func TestHeapListEdit_Program(t *testing.T) {
	t.Parallel()
	for _, flags := range [][]string{nil, {"--release"}, {"--backend", "native"}} {
		t.Run(strings.Join(append([]string{"build"}, flags...), " "), func(t *testing.T) {
			t.Parallel()
			src, want := heapListEditProgram+heapListEditMain, heapListEditWant+"compile time true\n"
			if len(flags) == 2 {
				src, want = heapListEditProgram+heapListEditNativeMain, heapListEditWant
			}
			r := runNative(t, buildNative(t, nil, src, flags...), "")
			wantRun(t, r, 0, want)
		})
	}
}

// TestHeapListEdit_Panics: SwapRemove out of range and a negative Truncate
// panic with code 2; a Truncate that would drop a linear element panics
// with code 11, as Clear does. Each exits 101 and names the call.
func TestHeapListEdit_Panics(t *testing.T) {
	t.Parallel()
	cases := []struct{ name, body, msg string }{
		{"swap negative", `var l := HeapList[int].New(a)
    defer l.Free(a)
    try l.Push(a, 1)
    _ = l.SwapRemove(-1)`, "HeapList.SwapRemove: index out of range"},
		{"swap at len", `var l := HeapList[int].New(a)
    defer l.Free(a)
    try l.Push(a, 1)
    _ = l.SwapRemove(1)`, "HeapList.SwapRemove: index out of range"},
		{"swap empty", `var l := HeapList[int].New(a)
    defer l.Free(a)
    _ = l.SwapRemove(0)`, "HeapList.SwapRemove: index out of range"},
		{"truncate negative", `var l := HeapList[int].New(a)
    defer l.Free(a)
    l.Truncate(-1)`, "HeapList.Truncate: negative length"},
		{"truncate linear", `var l := HeapList[Box[int]].New(a)
    defer l.Free(a)
    for i in 0..2 {
        b := try Box[int].New(a, i)
        l.Push(a, b) else {
            b.Free(a)
            return
        }
    }
    l.Truncate(1)`, "HeapList.Truncate of linear elements"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			src := "export Main(sys: &System): OutOfMemory!void {\n    a := sys.heap.Alloc()\n    " + c.body + "\n}\n"
			r := runProgram(t, src)
			wantRun(t, r, 101, "")
			if !strings.Contains(r.stderr, c.msg) {
				t.Errorf("stderr does not name %q:\n%s", c.msg, r.stderr)
			}
		})
	}
}
