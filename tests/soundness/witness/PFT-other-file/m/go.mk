// Go spawns RecvInto, declared in another file of m, then sends a local's address into its channel.
export Go(sys: &System, p: mut &i32): OutOfMemory!void {
    short: i32 = 22
    ch := try Chan[&i32].New(sys.heap.Alloc(), 1)
    scope s := sys.io.Scope() {
        s.go RecvInto(&ch, sys.io, p)
        ch.Send(sys.io, &short) else {} // <- E0505
    }
    ch.Free(sys.heap.Alloc())
}
