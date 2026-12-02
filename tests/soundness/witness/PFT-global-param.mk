// verdict: reject E0605
// prelude: yes
// note: a private task whose flows are inferred stores what it receives on ch into the Mutex it is given, here a global; the parent's send of `&short` after the spawn reaches the global. Accepted, Last refers to a dead frame
var Last: Mutex[?&i32] = Mutex.New(none)

Keep(ch: &Chan[&i32], io: Io, m: &Mutex[?&i32]) {
    v := ch.Recv(io) else {
        return
    }
    var g := m.Lock(io) else {
        return
    }
    defer g.Unlock()
    g.Store(some(v))
}

Go(sys: &System): OutOfMemory!void {
    short: i32 = 22
    ch := try Chan[&i32].New(sys.heap.Alloc(), 1)
    scope s := sys.io.Scope() {
        s.go Keep(&ch, sys.io, &Last)
        ch.Send(sys.io, &short) else {} // <- E0605
    }
    ch.Free(sys.heap.Alloc())
}

export Main(sys: &System): OutOfMemory|WriteError!void {
    try Go(sys)
}
