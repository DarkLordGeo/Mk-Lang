// verdict: reject E0505
// note: a generic private reader whose flows are inferred, spawned as a task: its inferred store of what ch holds into `*out` holds until the join, so the second task's `&short` reaches `*p`. Accepted, Main reads a dead frame through p
RecvInto[T](ch: &Chan[&T], io: Io, out: mut &T) {
    v := ch.Recv(io) else {
        return
    }
    *out = v
}

SendOne(ch: &Chan[&i32], io: Io, v: &i32 into ch) {
    ch.Send(io, v) else {}
}

Go(sys: &System, p: mut &i32): OutOfMemory!void {
    short: i32 = 22
    ch := try Chan[&i32].New(sys.heap.Alloc(), 1)
    scope s := sys.io.Scope() {
        s.go RecvInto(&ch, sys.io, p)
        s.go SendOne(&ch, sys.io, &short) // <- E0505
    }
    ch.Free(sys.heap.Alloc())
}

export Main(sys: &System): OutOfMemory|WriteError!void {
    long: i32 = 1
    var p := &long
    try Go(sys, mut p)
    try sys.Print("got {n}\n", (n: *p))
}
