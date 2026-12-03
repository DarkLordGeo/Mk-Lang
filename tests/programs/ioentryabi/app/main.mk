// Why: app calls lib.Kill, which another module defines and only a table
// no body reads uses as a value, so the call and the definition must agree
// on its ABI; Count ends in a become, which either backend emits.
// What: Main takes ops.Table's address (so the table's data, naming
// lib.Kill, is emitted), calls lib.Kill directly and prints its result.
// How: ioentryabi.out is the line every backend and profile must print.
import lib
import ops

Count(n: int, acc: int): int {
    if n == 0 {
        return acc
    }
    become Count(n - 1, acc + n)
}

export Main(sys: &System): OutOfMemory|WriteError!void {
    n := sys.args.Len() + ops.Probe(&ops.Table)
    r := lib.Kill(sys.io, Cast[uint](n))
    a := r.value
    b := r.os
    c := Count(10, 0)
    var out := sys.Stdout()
    try Print(mut out, "{a} {b} {c}\n", (a, b, c))
}
