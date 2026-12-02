// Why: clobber_abi("C") makes every caller-saved vector and mask register
// a discarded output, so an output of class xmm_reg, ymm_reg, zmm_reg or
// kreg beside it has no free register unless codegen gives it one.
// What: one function per output form (out, lateout, inout, inlateout, a
// discarded out, several outputs beside explicit vector registers, an f32
// and a Vec in xmm_reg, ymm_reg under avx2, zmm_reg and kreg under
// avx512f, an inout across a call that changes xmm0 to xmm5), each next
// to clobber_abi("C"); Main prints their results.
// How: run by internal/codegen TestClobberABIClassOutputsNative at dev and
// release on the host and built for the other x86_64 targets.
import std.simd

Seven(): u64 {
    return 7
}

// An inout read after a call of Seven through sym.
CallInOut(): f64 {
    var r: f64 = 1.0
    unsafe "Seven follows the C ABI and changes no xmm register" {
        asm("sub rsp, 40\ncall {f}\nadd rsp, 40\naddsd {r}, {r}", f: sym Seven, r: inout(xmm_reg) r, clobber_abi("C"))
    }
    return r
}

// TrashLow zeroes xmm0 to xmm5, which a C callee may change on both ABIs.
naked TrashLow() {
    unsafe "changes only caller-saved registers" {
        asm("xorps xmm0, xmm0\nxorps xmm1, xmm1\nxorps xmm2, xmm2\nxorps xmm3, xmm3\nxorps xmm4, xmm4\nxorps xmm5, xmm5\nret")
    }
}

// An inout read after a call of TrashLow: on Windows its register is one
// of xmm6 to xmm15, whose low halves a C callee keeps, so it is 2.
CallTrashInOut(): f64 {
    var r: f64 = 1.0
    unsafe "TrashLow follows the C ABI" {
        asm("sub rsp, 40\ncall {f}\nadd rsp, 40\naddsd {r}, {r}", f: sym TrashLow, r: inout(xmm_reg) r, clobber_abi("C"))
    }
    return r
}

// An out written after a call of Seven through sym, from rax.
CallOut(): f64 {
    var r: f64 = 0.0
    unsafe "Seven follows the C ABI; r is written after the call" {
        asm("sub rsp, 40\ncall {f}\nadd rsp, 40\ncvtsi2sd {r}, rax", f: sym Seven, r: out(xmm_reg) r, clobber_abi("C"))
    }
    return r
}

Out(y: f64): f64 {
    var r: f64 = 0.0
    unsafe "r = y + y" {
        asm("movsd {r}, {y}\naddsd {r}, {y}", r: out(xmm_reg) r, y: in(xmm_reg) y, clobber_abi("C"))
    }
    return r
}

LateOut(y: f64): f64 {
    var r: f64 = 0.0
    unsafe "r = y + y, r may share y's register" {
        asm("movsd {r}, {y}\naddsd {r}, {y}", r: lateout(xmm_reg) r, y: in(xmm_reg) y, clobber_abi("C"))
    }
    return r
}

InOut(y: f64): f64 {
    var r := y
    unsafe "r += r" {
        asm("addsd {r}, {r}", r: inout(xmm_reg) r, clobber_abi("C"))
    }
    return r
}

InLateOut(y: f64): f64 {
    var r := y
    unsafe "r += r" {
        asm("addsd {r}, {r}", r: inlateout(xmm_reg) r, clobber_abi("C"))
    }
    return r
}

Discarded(y: f64): f64 {
    var r: f64 = 0.0
    unsafe "t is scratch; r = y" {
        asm("xorps {t}, {t}\nmovsd {r}, {y}", t: out(xmm_reg) _, r: lateout(xmm_reg) r, y: in(xmm_reg) y, clobber_abi("C"))
    }
    return r
}

// Two class outputs beside an explicit input in xmm0 and an explicit
// output in xmm1: a = 2x, b = x + 1, z = x.
Several(x: f64): (a: f64, b: f64, z: f64) {
    var a: f64 = 0.0
    var b: f64 = 0.0
    var z: f64 = 0.0
    var one: f64 = 1.0
    unsafe "a, b and xmm1 are written from xmm0 and o" {
        asm("movsd {a}, xmm0\naddsd {a}, xmm0\nmovsd {b}, {o}\naddsd {b}, xmm0\nmovsd xmm1, xmm0", a: out(xmm_reg) a, b: lateout(xmm_reg) b, o: in(xmm_reg) one, in("xmm0") x, out("xmm1") z, clobber_abi("C"))
    }
    return (a: a, b: b, z: z)
}

// An f32 output in xmm_reg.
Single(x: f32): f32 {
    var r: f32 = 0.0
    unsafe "r = x + x" {
        asm("movss {r}, {x}\naddss {r}, {x}", r: out(xmm_reg) r, x: in(xmm_reg) x, clobber_abi("C"))
    }
    return r
}

AddVec(a: simd.Vec[i32, 4]): simd.Vec[i32, 4] {
    var r := a
    unsafe "r = a + a lane-wise" {
        asm("movdqa {r}, {a}\npaddd {r}, {a}", r: out(xmm_reg) r, a: in(xmm_reg) a, clobber_abi("C"))
    }
    return r
}

AddVec8(a: simd.Vec[i32, 8]): simd.Vec[i32, 8] cpu "avx2" {
    var r := a
    var s := a
    unsafe "r = a + a and s = r + a lane-wise" {
        asm("vpaddd {r}, {a}, {a}\nvpaddd {s}, {r}, {a}", r: out(ymm_reg) r, s: lateout(ymm_reg) s, a: in(ymm_reg) a, clobber_abi("C"))
    }
    return r +% s
}

AddVec16(a: simd.Vec[i32, 16]): simd.Vec[i32, 16] cpu "avx512f" {
    var r := a
    unsafe "r += a lane-wise" {
        asm("vpaddd {r}, {r}, {a}", r: inout(zmm_reg) r, a: in(zmm_reg) a, clobber_abi("C"))
    }
    return r
}

// A u16 through a kreg output and back through a kreg input.
MaskRound(x: u16): u16 cpu "avx512f" {
    var k: u16 = 0
    var r: u16 = 0
    unsafe "k holds x's bits, r reads them back" {
        asm("kmovw {k}, {x:e}", k: out(kreg) k, x: in(reg) x, clobber_abi("C"))
        asm("kmovw {r:e}, {k}", r: lateout(reg) r, k: in(kreg) k, clobber_abi("C"))
    }
    return r
}

export Main(sys: &System): WriteError!void {
    var w := sys.Stdout()
    try Print(mut w, "{a} {b}\n", (a: CallInOut(), b: CallOut()))
    try Print(mut w, "{a} {b} {c} {d} {e}\n", (a: Out(1.5), b: LateOut(1.5), c: InOut(1.5), d: InLateOut(1.5), e: Discarded(1.5)))
    s := Several(2.5)
    v := AddVec(simd.Vec[i32, 4].Iota()).ReduceSumWrap()
    try Print(mut w, "{a} {b} {z} {n} {v}\n", (a: s.a, b: s.b, z: s.z, n: Single(1.25), v: v))
    if simd.Cpu().Has("avx2") {
        var y: i32 = 0
        unsafe "Cpu() reports avx2, which AddVec8 needs" {
            y = AddVec8(simd.Vec[i32, 8].Iota()).ReduceSumWrap()
        }
        try Print(mut w, "avx2 {y}\n", (y: y))
    } else {
        try Print(mut w, "no avx2\n")
    }
    if simd.Cpu().Has("avx512f") {
        var z: i32 = 0
        var m: u16 = 0
        unsafe "Cpu() reports avx512f, which AddVec16 and MaskRound need" {
            z = AddVec16(simd.Vec[i32, 16].Iota()).ReduceSumWrap()
            m = MaskRound(0xa5c3)
        }
        try Print(mut w, "avx512f {z} {m}\n", (z: z, m: m))
    } else {
        try Print(mut w, "no avx512f\n")
    }
    try Print(mut w, "{t}\n", (t: CallTrashInOut()))
}
