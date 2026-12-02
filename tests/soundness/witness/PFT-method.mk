// verdict: reject E0505
// note: a private method whose flows are inferred, spawned as a task: it stores what its receiver's channel holds into `*out` until the join, so the parent's later send of `&short` reaches `*p`. Accepted, Main reads a dead frame through p
struct Inbox {
    ch: Chan[&i32]
}

Inbox.RecvInto(&self, io: Io, out: mut &i32) {
    v := self.ch.Recv(io) else {
        return
    }
    *out = v
}

Go(sys: &System, p: mut &i32): OutOfMemory!void {
    short: i32 = 22
    box := Inbox(ch: try Chan[&i32].New(sys.heap.Alloc(), 1))
    scope s := sys.io.Scope() {
        s.go box.RecvInto(sys.io, p)
        box.ch.Send(sys.io, &short) else {} // <- E0505
    }
}

export Main(sys: &System): OutOfMemory|WriteError!void {
    long: i32 = 1
    var p := &long
    try Go(sys, mut p)
    try sys.Print("got {n}\n", (n: *p))
}
