// verdict: reject E0505
// note: a private reader whose flows are inferred, spawned through a local fn value that names it: the task stores what ch holds into `*out` until the join, so the parent's later send of `&short` reaches `*p`. Accepted, Main reads a dead frame through p
RecvInto(ch: &Chan[&i32], io: Io, out: mut &i32) {
    v := ch.Recv(io) else {
        return
    }
    *out = v
}

Go(sys: &System, p: mut &i32): OutOfMemory!void {
    short: i32 = 22
    ch := try Chan[&i32].New(sys.heap.Alloc(), 1)
    f := RecvInto
    scope s := sys.io.Scope() {
        s.go f(&ch, sys.io, p)
        ch.Send(sys.io, &short) else {} // <- E0505
    }
    ch.Free(sys.heap.Alloc())
}

export Main(sys: &System): OutOfMemory|WriteError!void {
    long: i32 = 1
    var p := &long
    try Go(sys, mut p)
    try sys.Print("got {n}\n", (n: *p))
}
