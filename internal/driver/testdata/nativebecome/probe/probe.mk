// Why: a tail-called frame must hand its callees the stack the ABI
// promises, and a `become` may cross from one backend's code to the
// other's; only code the native backend does not emit can check either.
// What: Hops (the fn table the cross-backend chain dispatches through),
// Sp, Align and Relay.
// How: every function holds inline asm, so its pack is emitted by LLVM
// under --backend=native too. Sp reads the stack pointer; Align reads it in
// a frame that makes a call, which LLVM keeps 16-byte aligned only when its
// caller called it with an aligned stack.

export struct Hops {
    export fns: [2]fn(int, int, u64, u64, &Hops): int
}

// Sp is the stack pointer in this function's frame, a fixed distance below
// its caller's.
export Sp(): u64 {
    var sp: u64 = 0
    unsafe "reads the stack pointer" {
        asm("mov {sp}, rsp", out(reg) sp, options(nomem, nostack, preserves_flags))
    }
    return sp
}

Nop() {
    unsafe "an empty asm keeps this pack out of the native backend" {
        asm("", options(nomem, nostack, preserves_flags))
    }
}

// Align is the stack pointer mod 16 in a frame that calls Nop: 0 when the
// caller called it with the stack the ABI promises.
export Align(): u64 {
    var sp: u64 = 0
    unsafe "reads the stack pointer" {
        asm("mov {sp}, rsp", out(reg) sp, options(nomem, nostack, preserves_flags))
    }
    Nop()
    return sp & 15
}

// Relay passes the chain on through h's first entry: LLVM's code becomes a
// function the native backend emitted, through a fn value.
export Relay(n: int, acc: int, lo: u64, hi: u64, h: &Hops): int {
    unsafe "an empty asm keeps this pack out of the native backend" {
        asm("", options(nomem, nostack, preserves_flags))
    }
    f := h.fns[0]
    become f(n, acc + 5, lo, hi, h)
}
