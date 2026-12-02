// Why: a function that lends its `mut T` parameter on whole to a call keeps
// its parameter alias scopes only when the callee cannot make T reach other
// memory: a T with no pointer, reference or slice inside can only have its
// own bytes rewritten. A T that holds slices, even inside an array of
// structs or beside scalars, must end the scopes at the call.
// What: Main runs each pattern below for every index pair (i, j) and prints
// one wrapping hash per pattern; the same lines are right in dev, release
// and the native backend.
// How: K1..K5 lend a plain referent (a struct of scalars, a [16]u8, a struct
// with an inline array, a generic struct, a method receiver) beside a
// `mut []u8` or `mut []T` parameter and read both after the call. H1 lends a
// struct whose slices sit in an array of structs and swaps them; H2 lends a
// struct whose str field the callee replaces; H3..H5 lend structs holding an
// optional slice, an enum with a slice payload and a `&int`. The loop bounds come from the
// argument count, so LLVM cannot fold them.

struct Cur {
    i: int
    depth: int
}

struct Win {
    xs: [4]u32
    n: int
}

struct CurT[T] {
    v: T
    n: int
}

struct Pair {
    a: mut []u8
    b: mut []u8
}

struct Box {
    tag: int
    ps: [1]Pair
}

struct Tok {
    pos: int
    text: str
}

struct OptS {
    tag: int
    s: ?mut []u8
}

enum Src {
    Mem(s: mut []u8)
    Empty
}

struct HoldSrc {
    tag: int
    src: Src
}

struct WithRef {
    n: int
    r: &int
}

Bump(c: mut Cur, n: int) {
    c.i = c.i +% n
    c.depth = c.depth +% 1
}

Cur.Step(mut self, n: int) {
    self.i = self.i +% n +% 1
    self.depth = self.depth +% 2
}

Fill(a: mut [16]u8, j: int) {
    a[j] = a[j] +% 5
}

Push(w: mut Win, v: u32) {
    w.xs[w.n % 4] = v
    w.n = w.n +% 1
}

BumpG[T: Plain](c: mut CurT[T], v: T) {
    c.v = v
    c.n = c.n +% 1
}

SwapBox(bx: mut Box) {
    Swap(mut bx.ps[0].a, mut bx.ps[0].b)
}

Retext(t: mut Tok, s: str) {
    t.text = s
    t.pos = t.pos +% 1
}

TagOpt(o: mut OptS, n: int) {
    o.tag = o.tag +% n
}

TagSrc(h: mut HoldSrc, n: int) {
    h.tag = h.tag +% n
}

AddRef(w: mut WithRef, n: int) {
    w.n = w.n +% *w.r +% n
}

K1(c: mut Cur, buf: mut []u8, i: int, j: int): int {
    buf[i] = 1
    x := c.i
    Bump(c, j)
    buf[j] = buf[j] +% 2
    return x +% c.i *% 7 +% c.depth +% int(buf[i])
}

K2(a: mut [16]u8, b: mut []u8, i: int, j: int): int {
    a[i] = 3
    b[i] = 4
    Fill(a, j)
    b[j] = b[j] +% 1
    return int(a[i]) *% 11 +% int(b[i])
}

K3(w: mut Win, b: mut []u8, i: int, j: int): int {
    b[i] = 9
    Push(w, Trunc[u32](j))
    b[j] = b[j] +% 3
    return int(w.xs[i]) *% 13 +% w.n +% int(b[i])
}

K4[T: Plain](c: mut CurT[T], b: mut []T, i: int, j: int, v: T): T {
    b[i] = c.v
    BumpG(c, v)
    b[j] = c.v
    return b[i]
}

K5(c: mut Cur, buf: mut []u8, i: int, j: int): int {
    buf[i] = 6
    c.Step(j)
    buf[j] = buf[j] +% 1
    return c.i *% 5 +% c.depth +% int(buf[i])
}

H1(bx: mut Box, i: int, j: int): int {
    x := bx.ps[0].a[i]
    SwapBox(bx)
    bx.ps[0].b[j] = x +% 1
    SwapBox(bx)
    return int(bx.ps[0].a[i])
}

H2(t: mut Tok, buf: mut []u8, i: int, j: int): int {
    x := t.text.Byte(i)
    buf[j] = x
    Retext(t, "wxyz")
    return int(t.text.Byte(i)) *% 3 +% int(buf[i]) +% t.pos
}

H3(o: mut OptS, buf: mut []u8, i: int, j: int): int {
    buf[i] = 5
    TagOpt(o, j)
    buf[j] = buf[j] +% 1
    return o.tag *% 3 +% int(buf[i])
}

H4(h: mut HoldSrc, buf: mut []u8, i: int, j: int): int {
    buf[i] = 8
    TagSrc(h, j)
    buf[j] = buf[j] +% 2
    return h.tag *% 3 +% int(buf[i])
}

H5(w: mut WithRef, buf: mut []u8, i: int, j: int): int {
    buf[i] = 4
    AddRef(w, j)
    buf[j] = buf[j] +% 3
    return w.n *% 3 +% int(buf[i])
}

export Main(sys: &System): OutOfMemory|WriteError!void {
    z := sys.args.Len() - 1
    ar := sys.arena
    var c1 := Cur(i: 0, depth: 0)
    var b1 := try ar.Slice[u8](4)
    var a2: [16]u8 = [0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0]
    var b2 := try ar.Slice[u8](4)
    var w3 := Win(xs: [0, 0, 0, 0], n: 0)
    var b3 := try ar.Slice[u8](4)
    var c4 := CurT[u16](v: 2, n: 0)
    var b4 := try ar.Slice[u16](4)
    var c5 := Cur(i: 0, depth: 0)
    var b5 := try ar.Slice[u8](4)
    var x6 := Box(tag: 1, ps: [Pair(a: try ar.Slice[u8](4), b: try ar.Slice[u8](4))])
    var t7 := Tok(pos: 0, text: "abcd")
    var b7 := try ar.Slice[u8](4)
    var o8 := OptS(tag: 0, s: none)
    var b8 := try ar.Slice[u8](4)
    var h9 := HoldSrc(tag: 0, src: Src.Empty)
    var b9 := try ar.Slice[u8](4)
    k10 := 7
    var w10 := WithRef(n: 0, r: &k10)
    var b10 := try ar.Slice[u8](4)
    var r := [0, 0, 0, 0, 0, 0, 0, 0, 0, 0]
    for i in z..4 {
        for j in z..4 {
            r[0] = r[0] *% 3 +% K1(mut c1, b1, i, j)
            r[1] = r[1] *% 3 +% K2(mut a2, b2, i, j)
            r[2] = r[2] *% 3 +% K3(mut w3, b3, i, j)
            r[3] = r[3] *% 3 +% int(K4(mut c4, b4, i, j, Trunc[u16](i +% j *% 4)))
            r[4] = r[4] *% 3 +% K5(mut c5, b5, i, j)
            r[5] = r[5] *% 3 +% H1(mut x6, i, j)
            r[6] = r[6] *% 3 +% H2(mut t7, b7, i, j)
            r[7] = r[7] *% 3 +% H3(mut o8, b8, i, j)
            r[8] = r[8] *% 3 +% H4(mut h9, b9, i, j)
            r[9] = r[9] *% 3 +% H5(mut w10, b10, i, j)
        }
    }
    var out := sys.Stdout()
    for k in 0..r.Len() {
        try Print(mut out, "{k}:{v}\n", (k: k, v: r[k]))
    }
}
