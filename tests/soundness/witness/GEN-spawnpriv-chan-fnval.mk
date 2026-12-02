// verdict: reject E0505
// Why: spawning a module-private function through a local fn value bound to it must keep the same task flows as spawning it by name.
// What: f names Tr, which stores what ch holds into *out; the send of &short after the spawn reaches *p.
// How: the local is exact, so the spawn resolves to Tr and its inferred boundary writes.
Tr(ch: &Chan[&i64], io: Io, out: mut &i64) {
    v := ch.Recv(io) else {
        return
    }
    *out = v
}

Tg(sys: &System, p: mut &i64): OutOfMemory!void {
    short: i64 = 22
    ch := try Chan[&i64].New(sys.heap.Alloc(), 1)
    f := Tr
    scope s := sys.io.Scope() {
        s.go f(&ch, sys.io, p)
        ch.Send(sys.io, &short) else {} // <- E0505
    }
    ch.Free(sys.heap.Alloc())
}

export Main(sys: &System): OutOfMemory|WriteError!void {
    long: i64 = 1
    var p := &long
    try Tg(sys, mut p)
    try sys.Print("got {n}\n", (n: *p))
}
