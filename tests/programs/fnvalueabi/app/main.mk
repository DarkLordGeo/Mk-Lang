// Why: app's pack is native-eligible and calls directly the functions glue
// uses as values, and uses glue.H, an LLVM-emitted function, as a value.
// What: Main prints three sums: direct calls, glue's value calls, and
// app's own value calls of glue.H.
// How: fnvalueabi.out is the line every backend and profile must print.
import glue
import lib

export Main(sys: &System): OutOfMemory|WriteError!void {
    n := sys.args.Len()
    x := lib.Pair(a: n + 4, b: n + 9)
    a := lib.Sum(lib.F(x)) + lib.Sum(lib.G(x)) + lib.Sum(lib.Rec[i16](x, 3)) + lib.Sum(glue.H(x))
    b := glue.ByArgument(x) + glue.ByArray(x, 0) + glue.ByArray(x, 1) + glue.ByStruct(x)
    hs := [glue.H, lib.F]
    c := lib.Sum(lib.Apply(glue.H, x)) + lib.Sum(hs[n - 1](x))
    var out := sys.Stdout()
    try Print(mut out, "{a} {b} {c}\n", (a, b, c))
}
