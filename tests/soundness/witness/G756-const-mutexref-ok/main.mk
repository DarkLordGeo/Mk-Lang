// verdict: ok
// Why: a const of another module is judged by its value, not its type: k.D's type holds `m: ?&Mutex[?&i32]`, which takes stores, but its value sets m to none and reaches nothing.
// What: F copies k.D, puts the caller's slice in it and returns it under `from d`; the program is accepted.
// How: judged by its type, k.D would be global memory that takes stores, and the copy returned `from d` would hold it: E0602 at the return. Mutant M-D756-constvalue-precision judges it so. A const of the body's own module is still judged by its type, since its value is written only after the module's bodies are borrow-checked.
import k

F(d: []u8): k.L from d {
    var l := k.D
    l.d = d
    return l
}

export Main(sys: &System): WriteError!void {
    var b: [2]u8 = [1, 2]
    l := F(b[..])
    try sys.Print("{n}\n", (n: l.d.Len()))
}
