// Why: every chain's result, and a panic after becomes, must read the same
// from each backend's build.
// What: Main runs the mode its argument names: "ok" prints each chain's
// result, "panic" panics in chains.Leaf reached by becomes from Main and
// "cross" the same under keep.Through, a frame of LLVM's code.
// How: Count, Even, Ping, Carry and Talk run 10,000,000 steps, Many
// 1,000,003 and Keep's Count 1,000,000: a frame per step would overflow the
// 16 MiB main stack.
import chains
import keep
import probe
import std.atomic

export Main(sys: &System): WriteError!void {
    mode := sys.args[1]
    xs := [1, 2, 3]
    if mode == "panic" {
        r := chains.Fall(xs[..], 5, 0)
        try sys.Print("unreached {r}\n", (r))
        return
    }
    if mode == "cross" {
        r := keep.Through(xs[..], 5)
        try sys.Print("unreached {r}\n", (r))
        return
    }
    n := 10000000
    max: u64 = 18446744073709551615
    c := chains.Count(n, 0, max, 0)
    e := chains.Even(n, 0, 0)
    hops := probe.Hops(fns: [chains.Ping2, keep.Pong])
    p := chains.Ping(n, 0, max, 0, &hops)
    try sys.Print("count {c}\neven {e}\nping {p}\n", (c, e, p))
    m := chains.Many(1, 0.5, 2, 1.5, 3, 2.5, 4, 3.5, 5, 4.5, chains.Pt(x: 3, y: 9), 1000003)
    b := chains.Carry(chains.Big(a: 1, b: 2, c: 3), chains.Pair(a: 40, b: 50), chains.Pt(x: 0, y: 0), n)
    t := chains.Tally(hits: atomic.AtomicInt.New(5), base: 6, step: 7)
    k := chains.Tick(t, 1000)
    // 2310 * 13000039 and 2310 * 16999711: the other factors are coprime,
    // so the greatest common divisor is 2310, and after 8 steps of Euclid's
    // the pair is below 1,000,000: the chain ends in std.math's Gcd.
    g := chains.Gcd(30030090090, 39269332410)
    try sys.Print("many {m}\ncarry {a} {bb} {cc}\ntick {k}\ngcd {g}\n", (m, a: b.a, bb: b.b, cc: b.c, k, g))
    w := try chains.Talk(sys, n, 0)
    kr := keep.Keep(1000000)
    try sys.Print("talk {w}\nkeep {r} {ch}\n", (w, r: kr.res, ch: kr.changed))
}
