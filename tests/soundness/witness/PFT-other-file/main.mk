// verdict: reject E0505
// note: a module-private reader whose flows are inferred, declared in one file of module m and spawned as a task in another (m/go.mk): its inferred store of what ch holds into `*out` holds until the join, so the parent's later send of `&short` reaches `*p`. Accepted, Main reads a dead frame through p
import m

export Main(sys: &System): OutOfMemory|WriteError!void {
    long: i32 = 1
    var p := &long
    try m.Go(sys, mut p)
    try sys.Print("got {n}\n", (n: *p))
}
