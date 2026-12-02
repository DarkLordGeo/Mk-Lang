// verdict: reject E0505
// note: a private task whose flows are inferred reads the channel behind one field of a struct it borrows and stores what it receives into `*out`; the parent's later send into that channel reaches `*p`. Accepted, Main reads a dead frame through p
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
        pr.a.Send(sys.io, &short) else {} // <- E0505
    }
}

export Main(sys: &System): OutOfMemory|WriteError!void {
    long: i32 = 1
    var p := &long
    try Go(sys, mut p)
    try sys.Print("got {n}\n", (n: *p))
}
