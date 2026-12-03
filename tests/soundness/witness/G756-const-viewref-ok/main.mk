// verdict: ok
// note: a precision witness for the const value rule: k's const D of a struct with `p: ?&url.Url`, set to none, copied and returned `from d`. Its value reaches nothing, so D takes no store, and the program is accepted. A const of the body's own module is still judged by its type: its value is written only after the module's bodies are borrow-checked. url.Url is a read-only `view struct`, so a reference to one takes no store by its type either, and the const's type alone gives the same verdict: mutant M-D756-constvalue-precision, which judges the const by its type, accepts it too. G756-const-mutexref-ok and G756-const-mutexref-order-ok, whose const holds `?&Mutex[?&i32]`, are the row's witnesses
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
