// Why: app's pack has a tail call (Count), so the LLVM backend emits it
// under --backend=native too, while lib's pack, which defines Kill, may be
// emitted natively.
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
