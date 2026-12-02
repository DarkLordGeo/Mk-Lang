// verdict: ok
// Why: the generator's accepted half of the spawned module-private function forms must stay accepted.
// What: Tw, Th and a reader of a channel are spawned with a static's loan; the stores outlive p's referent.
// How: by name, through an exact local and through a forwarder, and a channel send of a static after the spawn.
const KS: i64 = 5

Tw(out: mut &i64, v: &i64) {
    *out = v
}

Th(out: mut &i64, v: &i64) {
    Tw(out, v)
}

Tr(ch: &Chan[&i64], io: Io, out: mut &i64) {
    v := ch.Recv(io) else {
        return
    }
    *out = v
}

ByName(io: Io, p: mut &i64) {
    scope s := io.Scope() {
        s.go Tw(p, &KS)
    }
}

ByLocal(io: Io, p: mut &i64) {
    f := Tw
    scope s := io.Scope() {
        s.go f(p, &KS)
    }
}

Forwarded(io: Io, p: mut &i64) {
    scope s := io.Scope() {
        s.go Th(p, &KS)
    }
}

Sent(sys: &System, p: mut &i64): OutOfMemory!void {
    ch := try Chan[&i64].New(sys.heap.Alloc(), 1)
    scope s := sys.io.Scope() {
        s.go Tr(&ch, sys.io, p)
        ch.Send(sys.io, &KS) else {}
    }
    ch.Free(sys.heap.Alloc())
}

export Main(sys: &System): OutOfMemory|WriteError!void {
    long: i64 = 1
    var p := &long
    ByName(sys.io, mut p)
    ByLocal(sys.io, mut p)
    Forwarded(sys.io, mut p)
    try Sent(sys, mut p)
    try sys.Print("got {n}\n", (n: *p))
}
