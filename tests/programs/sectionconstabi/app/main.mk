// Calls lib's functions directly from a pack with a tail call (Count).
import lib
import tab

Count(n: int, acc: int): int {
    if n == 0 {
        return acc
    }
    become Count(n - 1, acc + n)
}

Total(x: lib.Trio): int {
    return x.a + x.b * 100 + x.c * 10000
}

export Main(sys: &System): OutOfMemory|WriteError!void {
    n := sys.args.Len() + tab.Seed()
    x := lib.Pair(a: n + 4, b: n + 9)
    a := Total(lib.F(x))
    b := Total(lib.Rec[i16](x, 3)) + Total(lib.Rec[u16](x, 4))
    c := Count(10, 0)
    var out := sys.Stdout()
    try Print(mut out, "{a} {b} {c}\n", (a, b, c))
}
