// verdict: reject E0505
// Why: a spawned module-private function keeps its inferred flows until its scope joins, so a later send into the channel it reads reaches the place it writes.
// What: Tr stores what ch holds into *out; Tg sends &short after spawning it, so *p would refer to short after Tg returns.
// How: the task flow comes from Tr's inferred boundary writes, since Tr declares no clause.
Tr(ch: &Chan[&i64], io: Io, out: mut &i64) {
    v := ch.Recv(io) else {
        return
    }
    *out = v
}

Tg(sys: &System, p: mut &i64): OutOfMemory!void {
    short: i64 = 22
    ch := try Chan[&i64].New(sys.heap.Alloc(), 1)
    scope s := sys.io.Scope() {
        s.go Tr(&ch, sys.io, p)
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
