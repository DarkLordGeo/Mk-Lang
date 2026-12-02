// Why: on aarch64 clobber_abi("C") makes v0 to v31 discarded outputs, so a
// vreg output beside it has no free register unless codegen gives it one.
// What: vreg outputs of every kind and width (f32, f64, an 8- and a 16-byte
// Vec) next to clobber_abi("C").
// How: built for aarch64-linux and aarch64-macos at dev and release by
// internal/codegen TestClobberABIClassOutputsNative.
import std.simd

Single(x: f32): f32 {
    var r: f32 = 0.0
    unsafe "r = x + x" {
        asm("fadd {r:s}, {x:s}, {x:s}", r: out(vreg) r, x: in(vreg) x, clobber_abi("C"))
    }
    return r
}

Double(x: f64): f64 {
    var r: f64 = 0.0
    unsafe "r = x + x" {
        asm("fadd {r:d}, {x:d}, {x:d}", r: lateout(vreg) r, x: in(vreg) x, clobber_abi("C"))
    }
    return r
}

InOut(x: f32): f32 {
    var r := x
    unsafe "r += r" {
        asm("fadd {r:s}, {r:s}, {r:s}", r: inout(vreg) r, clobber_abi("C"))
    }
    return r
}

Half(a: simd.Vec[i32, 2]): simd.Vec[i32, 2] {
    var r := a
    unsafe "r += r lane-wise" {
        asm("add {r}.2s, {r}.2s, {r}.2s", r: inlateout(vreg) r, clobber_abi("C"))
    }
    return r
}

Full(a: simd.Vec[i32, 4]): simd.Vec[i32, 4] {
    var r := a
    unsafe "r = a + a lane-wise; t is scratch" {
        asm("movi {t}.16b, #0\nadd {r}.4s, {a}.4s, {a}.4s", r: out(vreg) r, t: out(vreg) _, a: in(vreg) a, in("v0") a, clobber_abi("C"))
    }
    return r
}

export Main(sys: &System): WriteError!void {
    var w := sys.Stdout()
    h := Half(simd.Vec[i32, 2].Iota()).ReduceSumWrap()
    f := Full(simd.Vec[i32, 4].Iota()).ReduceSumWrap()
    try Print(mut w, "{a} {b} {c} {h} {f}\n", (a: Single(1.5), b: Double(2.5), c: InOut(0.75), h: h, f: f))
}
