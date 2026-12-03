// Why: code the native backend emits is called by code it does not emit,
// which keeps its values in callee-saved registers across the call, and a
// panic's backtrace walks frames of both.
// What: Pong (LLVM's half of chains' four-function cycle), Keep (calls
// chains.Entry with every Win64 callee-saved register it may name holding
// a known value) and Through (a frame of LLVM's code under a panic).
// How: every function holds inline asm, so its pack is emitted by LLVM
// under --backend=native too. Keep's asm is Win64's convention: it loads
// r12 to r15, rdi, rsi, xmm6 and xmm7, aligns the stack, reserves the
// shadow space, calls Entry with n in rcx and returns Entry's result and
// the bits of those registers that changed.
import chains
import probe

// Pong becomes chains.Ping by name: LLVM's code becomes a function the
// native backend emitted.
export Pong(n: int, acc: int, lo: u64, hi: u64, h: &probe.Hops): int {
    unsafe "an empty asm keeps this pack out of the native backend" {
        asm("", options(nomem, nostack, preserves_flags))
    }
    become chains.Ping(n, acc + 7, lo, hi, h)
}

// Keep is chains.Entry(n) and the changed bits of the callee-saved
// registers across the call: 0 when Entry kept them all.
export Keep(n: int): (res: int, changed: u64) {
    var c: u64 = Cast[u64](n)
    var r: u64 = 0
    unsafe "the template saves the stack pointer itself and names every register it changes" {
        asm("mov r10, rsp\nand rsp, -16\nsub rsp, 48\nmov [rsp + 40], r10\nmov r12, 0x1201120112011201\nmov r13, 0x1301130113011301\nmov r14, 0x1401140114011401\nmov r15, 0x1501150115011501\nmov rdi, 0x0d010d010d010d01\nmov rsi, 0x0e010e010e010e01\nmovq xmm6, r12\nmovq xmm7, r13\ncall {e}\nmov rsp, [rsp + 40]\nmov rcx, 0x1201120112011201\nxor rcx, r12\nmov rdx, 0x1301130113011301\nxor rdx, r13\nor rcx, rdx\nmov rdx, 0x1401140114011401\nxor rdx, r14\nor rcx, rdx\nmov rdx, 0x1501150115011501\nxor rdx, r15\nor rcx, rdx\nmov rdx, 0x0d010d010d010d01\nxor rdx, rdi\nor rcx, rdx\nmov rdx, 0x0e010e010e010e01\nxor rdx, rsi\nor rcx, rdx\nmovq rdx, xmm6\nmov r8, 0x1201120112011201\nxor rdx, r8\nor rcx, rdx\nmovq rdx, xmm7\nmov r8, 0x1301130113011301\nxor rdx, r8\nor rcx, rdx",
            e: sym chains.Entry, inout("rcx") c, out("rax") r,
            out("rdx") _, out("r8") _, out("r9") _, out("r10") _, out("r11") _,
            out("r12") _, out("r13") _, out("r14") _, out("r15") _, out("rdi") _, out("rsi") _,
            out("xmm0") _, out("xmm1") _, out("xmm2") _, out("xmm3") _, out("xmm4") _, out("xmm5") _,
            out("xmm6") _, out("xmm7") _)
    }
    return (res: Cast[int](r), changed: c)
}

// Through calls chains.Fall from a frame of LLVM's code.
export Through(xs: []int, n: int): int {
    unsafe "an empty asm keeps this pack out of the native backend" {
        asm("", options(nomem, nostack, preserves_flags))
    }
    return chains.Fall(xs, n, 0)
}
