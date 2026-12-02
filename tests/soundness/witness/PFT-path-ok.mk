// verdict: ok
// note: a private task whose flows are inferred reads only the channel behind field a; the parent's send into the channel behind field b never reaches `*p`
struct Pair {
    a: Chan[&i32]
    b: Chan[&i32]
}

RecvA(pr: &Pair, io: Io, out: mut &i32) {
    v := pr.a.Recv(io) else {
        return
    }
    *out = v
}

Go(sys: &System, p: mut &i32): OutOfMemory!void {
    short: i32 = 22
    pr := Pair(a: try Chan[&i32].New(sys.heap.Alloc(), 1), b: try Chan[&i32].New(sys.heap.Alloc(), 1))
    scope s := sys.io.Scope() {
        s.go RecvA(&pr, sys.io, p)
        pr.b.Send(sys.io, &short) else {}
    }
}

export Main(sys: &System): OutOfMemory|WriteError!void {
    long: i32 = 1
    var p := &long
    try Go(sys, mut p)
    try sys.Print("got {n}\n", (n: *p))
}
