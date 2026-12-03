// Why: a heap list is filled with one value or cut to a length as often as
// an arena list, and the copies Resize makes must be of a plain value.
// What: TestHeapListResize_Program, TestHeapListResize_Panics and
// TestHeapListResize_NotPlain.
// How: one program grows and shrinks lists of ints and of a struct through
// Resize, from a generic body that fills twice with one value, and through
// a Failing allocator that leaves the list unchanged, in dev, --release and
// the native backend; the panics are their own programs; mk check of a
// non-plain element and of an unbounded generic caller draws E0701.

package std

import (
	"strings"
	"testing"
)

// heapListResizeProgram prints what Resize leaves.
const heapListResizeProgram = `import std.mem

struct P {
    a: u8
    b: i64
}

impl Format for P {
    Format(&self, w: mut Writer): WriteError!void {
        a := self.a
        b := self.b
        try Print(w, "P({a} {b})", (a, b))
    }
}

// Fill resizes l to n and then to n + 2 with the same x: a plain T is
// copied, so a second store of x is allowed.
Fill[T: Plain](h: &Alloc, l: mut HeapList[T], n: int, x: T): OutOfMemory!void {
    try l.Resize(h, n, x)
    try l.Resize(h, n + 2, x)
}

Run(h: &Alloc, w: mut Writer): OutOfMemory|WriteError!void {
    var l := HeapList[int].New(h)
    defer l.Free(h)
    try l.Resize(h, 3, 7)
    a := l.Items()
    try Print(w, "grow {a}\n", (a))
    try l.Push(h, 1)
    try l.Resize(h, 2, 0)
    b := l.Items()
    try Print(w, "shrink {b}\n", (b))
    try l.Resize(h, 2, 9)
    c := l.Items()
    try Print(w, "same {c}\n", (c))
    try l.Resize(h, 20, 5)
    n := l.Len()
    last := l.Items()[19]
    try l.Resize(h, 0, 0)
    z := l.Len()
    try Fill(h, mut l, 2, 4)
    f := l.Items()
    try Print(w, "ints {n} {last} {z} {f}\n", (n, last, z, f))
    var pl := HeapList[P].New(h)
    defer pl.Free(h)
    try pl.Resize(h, 2, P(a: 1, b: -1))
    try pl.Resize(h, 1, P(a: 2, b: -2))
    try Fill(h, mut pl, 1, P(a: 3, b: -3))
    p := pl.Items()
    try Print(w, "struct {p}\n", (p))
}

// Oom fails every request after the first, so the growth of a Resize fails:
// the list keeps its length and items, and a Resize within the capacity does
// not allocate.
Oom(h: &Alloc, w: mut Writer): OutOfMemory|WriteError!void {
    f := mem.Failing.NewFrom(h, 1)
    a := f.Alloc()
    var l := HeapList[int].New(a)
    defer l.Free(a)
    try l.Resize(a, 4, 1)
    var failed := false
    l.Resize(a, 100, 2) else {
        failed = true
    }
    n := l.Len()
    xs := l.Items()
    try Print(w, "oom {failed} {n} {xs}\n", (failed, n, xs))
    try l.Resize(a, 3, 0)
    try l.Resize(a, 4, 6)
    ys := l.Items()
    try Print(w, "within {ys}\n", (ys))
}

export Main(sys: &System): OutOfMemory|WriteError!void {
    var out := sys.Stdout()
    try Run(sys.heap.Alloc(), mut out)
    try Oom(sys.heap.Alloc(), mut out)
    try out.Flush()
}
`

// heapListResizeWant is heapListResizeProgram's output.
const heapListResizeWant = `grow [7, 7, 7]
shrink [7, 7]
same [7, 7]
ints 20 5 0 [4, 4, 4, 4]
struct [P(1 -1), P(3 -3), P(3 -3)]
oom true 4 [1, 1, 1, 1]
within [1, 1, 1, 6]
`

// TestHeapListResize_Program: Resize grows, shrinks and fills, at most one
// growth per call, in a dev build, in --release and with the native
// backend; a failed growth leaves the list as it was.
func TestHeapListResize_Program(t *testing.T) {
	t.Parallel()
	for _, flags := range [][]string{nil, {"--release"}, {"--backend", "native"}} {
		t.Run(strings.Join(append([]string{"build"}, flags...), " "), func(t *testing.T) {
			t.Parallel()
			r := runNative(t, buildNative(t, nil, heapListResizeProgram, flags...), "")
			wantRun(t, r, 0, heapListResizeWant)
		})
	}
}

// TestHeapListResize_Panics: a negative length panics with code 2, and a
// growth with another allocator with code 12; each exits 101 and names
// the call.
func TestHeapListResize_Panics(t *testing.T) {
	t.Parallel()
	cases := []struct{ name, body, msg string }{
		{"negative", `var l := HeapList[int].New(a)
    defer l.Free(a)
    try l.Resize(a, -1, 0)`, "HeapList.Resize: negative length"},
		{"wrong allocator", `var other := try Arena.New(sys.heap)
    defer other.Free()
    var l := HeapList[int].New(a)
    defer l.Free(a)
    try l.Resize(other.Alloc(), 3, 0)`, "HeapList.Resize"},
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

// TestHeapListResize_NotPlain: a Resize of a linear element, and one in a
// generic body whose T is not bounded Plain, is E0701 at the call, and std
// draws nothing.
func TestHeapListResize_NotPlain(t *testing.T) {
	t.Parallel()
	src := `F(a: &Alloc, l: mut HeapList[Box[int]], b: Box[int]): OutOfMemory!void {
    try l.Resize(a, 2, b)
}

G[T](a: &Alloc, l: mut HeapList[T], x: T): OutOfMemory!void {
    try l.Resize(a, 2, x)
}

export Main(sys: &System) {
}
`
	out, _ := checkProgram(t, nil, src)
	if got := strings.Join(diagCodes(out), ","); got != "2 E0701,6 E0701" {
		t.Errorf("diagnostics %q, want %q\n%s", got, "2 E0701,6 E0701", out)
	}
	if strings.Contains(out, "std/") {
		t.Errorf("std drew a diagnostic:\n%s", out)
	}
}
