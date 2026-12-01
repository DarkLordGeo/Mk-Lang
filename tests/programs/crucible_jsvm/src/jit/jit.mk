// W^X x86-64 JIT engine using vm.CodeRegion.EditRange and runtime.AddFaultFilter / RemoveFaultFilter.

import std.raw
import std.runtime
import std.vm

var JitCodeLo: raw.Atomic[u64] = raw.Atomic[u64].New(0)
var JitCodeHi: raw.Atomic[u64] = raw.Atomic[u64].New(0)
var JitGuardAddr: raw.Atomic[u64] = raw.Atomic[u64].New(0)
var JitGuardBonus: raw.Atomic[u64] = raw.Atomic[u64].New(0)
var JitFaultCount: raw.Atomic[u64] = raw.Atomic[u64].New(0)

// JitTrapFilter catches the safepoint poll read inside the JIT CodeRegion
// against the Prot.None guard page, supplies the safepoint bonus in R11,
// advances RIP past the 3-byte `mov r11, [r10]` instruction, and resumes.
JitTrapFilter(c: &runtime.FaultContext): runtime.FaultAction {
    if c.Kind() != runtime.FaultKind.Access {
        return runtime.FaultAction.Pass
    }
    lo := Trunc[uint](JitCodeLo.Load())
    hi := Trunc[uint](JitCodeHi.Load())
    guard := Trunc[uint](JitGuardAddr.Load())
    if c.Pc() < lo || c.Pc() >= hi || c.Addr() != guard {
        return runtime.FaultAction.Pass
    }
    _ = JitFaultCount.Add(1)
    var next := *c
    next.SetReg(11, JitGuardBonus.Load())
    next.SetPc(c.Pc() + 3)
    return runtime.FaultAction.Resume(ctx: next)
}

export linear mut view struct JitEngine {
    code: vm.CodeRegion
    guard: vm.Region
    ps: int
    has_tier1: bool
    has_tier2: bool
}

export JitEngine.New(): JitEngine {
    unsafe "allocates 2-page CodeRegion and 1-page Prot.None guard Region" {
        ps := vm.PageSize()
        var c := vm.CodeRegion.Reserve(2 * ps).Must()
        c.Commit(0, ps).Must()
        var g := vm.Reserve(ps, ps).Must()
        g.Commit(0, ps).Must()
        g.Protect(0, ps, vm.Prot.None).Must()
        JitCodeLo.Store(u64(c.Entry(0)))
        JitCodeHi.Store(u64(c.Entry(0)) + Cast[u64](2 * ps))
        JitGuardAddr.Store(u64(g.Base()))
        return JitEngine(code: c, guard: g, ps: ps, has_tier1: false, has_tier2: false)
    }
}

export JitEngine.Free(self) {
    JitEngine(code, guard, ps: _, has_tier1: _, has_tier2: _) := self
    unsafe "releasing owned vm.CodeRegion and vm.Region" {
        code.Release()
        guard.Release()
    }
}

// EmitX64HotLoop writes x86-64 machine code for fn(count: u64, factor: u64): u64:
//   acc = bonus (from faulted guard read into r11)
//   for i in 0..count { acc += (i * factor) ^ xor_imm }
EmitX64HotLoop(dst: mut []u8, guard_addr: u64, xor_imm: u8): int {
    var k := 0
    if Target.os == Os.Windows {
        // Win64 ABI: count = rcx, factor = rdx -> r8 = rcx, rcx = rdx
        dst[k] = 0x49
        dst[k + 1] = 0x89
        dst[k + 2] = 0xC8
        dst[k + 3] = 0x48
        dst[k + 4] = 0x89
        dst[k + 5] = 0xD1
        k += 6
    } else {
        // SysV ABI: count = rdi, factor = rsi -> r8 = rdi, rcx = rsi
        dst[k] = 0x49
        dst[k + 1] = 0x89
        dst[k + 2] = 0xF8
        dst[k + 3] = 0x48
        dst[k + 4] = 0x89
        dst[k + 5] = 0xF1
        k += 6
    }
    // xor eax, eax; xor r9d, r9d
    dst[k] = 0x31
    dst[k + 1] = 0xC0
    dst[k + 2] = 0x45
    dst[k + 3] = 0x31
    dst[k + 4] = 0xC9
    k += 5
    // movabs r10, guard_addr (49 BA <8B LE>)
    dst[k] = 0x49
    dst[k + 1] = 0xBA
    k += 2
    for i in 0..8 {
        dst[k + i] = Trunc[u8]((guard_addr >> Trunc[u64](i * 8)) & 0xFF)
    }
    k += 8
    // mov r11, [r10] (4D 8B 1A) -- 3 bytes, faults on Prot.None guard page!
    dst[k] = 0x4D
    dst[k + 1] = 0x8B
    dst[k + 2] = 0x1A
    k += 3
    // movzx r11d, r11b (45 0F B6 DB)
    dst[k] = 0x45
    dst[k + 1] = 0x0F
    dst[k + 2] = 0xB6
    dst[k + 3] = 0xDB
    k += 4
    // add rax, r11 (4C 01 D8)
    dst[k] = 0x4C
    dst[k + 1] = 0x01
    dst[k + 2] = 0xD8
    k += 3
    // loop_head: cmp r9, r8 (4D 39 C1)
    dst[k] = 0x4D
    dst[k + 1] = 0x39
    dst[k + 2] = 0xC1
    // jae +19 (73 13)
    dst[k + 3] = 0x73
    dst[k + 4] = 0x13
    // mov r10, r9 (4D 89 CA)
    dst[k + 5] = 0x4D
    dst[k + 6] = 0x89
    dst[k + 7] = 0xCA
    // imul r10, rcx (4C 0F AF D1)
    dst[k + 8] = 0x4C
    dst[k + 9] = 0x0F
    dst[k + 10] = 0xAF
    dst[k + 11] = 0xD1
    // xor r10, xor_imm (49 83 F2 <imm8>)
    dst[k + 12] = 0x49
    dst[k + 13] = 0x83
    dst[k + 14] = 0xF2
    dst[k + 15] = xor_imm
    // add rax, r10 (4C 01 D0)
    dst[k + 16] = 0x4C
    dst[k + 17] = 0x01
    dst[k + 18] = 0xD0
    // inc r9 (49 FF C1)
    dst[k + 19] = 0x49
    dst[k + 20] = 0xFF
    dst[k + 21] = 0xC1
    // jmp -24 (EB E8)
    dst[k + 22] = 0xEB
    dst[k + 23] = 0xE8
    // ret (C3)
    dst[k + 24] = 0xC3
    return k + 25
}

// RunTier compiles (on demand via EditRange) and executes either tier 1 (page 0)
// or tier 2 (page 1), protected by AddFaultFilter / RemoveFaultFilter.
export JitEngine.RunTier(mut self, tier: u16, count: u64, factor: u64): (val: u64, faults: u64) {
    if Target.arch != Arch.X64 {
        raw.Fail(8, "crucible_jsvm: JIT requires x86-64 target")
    }
    page_off := if tier <= 1 { 0 } else { self.ps }
    xor_imm: u8 = if tier <= 1 { 0x5A } else { 0x3C }
    bonus: u64 = if tier <= 1 { 37 } else { 19 }
    unsafe "EditRange, AddFaultFilter, RemoveFaultFilter, and FnFromAddr execute W^X JIT code" {
        if tier <= 1 && !self.has_tier1 {
            var w := self.code.EditRange(0, self.ps).Must()
            defer w.Done()
            n := EmitX64HotLoop(w.Bytes(), u64(self.guard.Base()), xor_imm)
            w.Flush(0, n)
            self.has_tier1 = true
        } else if tier > 1 && !self.has_tier2 {
            self.code.Commit(self.ps, self.ps).Must()
            var w := self.code.EditRange(self.ps, self.ps).Must()
            defer w.Done()
            n := EmitX64HotLoop(w.Bytes(), u64(self.guard.Base()), xor_imm)
            w.Flush(0, n)
            self.has_tier2 = true
        }
        JitGuardBonus.Store(bonus)
        fid := runtime.AddFaultFilter(JitTrapFilter)
        defer runtime.RemoveFaultFilter(fid)
        before_hits := JitFaultCount.Load()
        stub := raw.FnFromAddr[fn(u64, u64): u64](self.code.Entry(page_off))
        res := stub(count, factor)
        after_hits := JitFaultCount.Load()
        return (val: res, faults: after_hits - before_hits)
    }
}

export JitFaultTotal(): u64 {
    return JitFaultCount.Load()
}
