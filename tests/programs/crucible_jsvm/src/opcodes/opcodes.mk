// Stage 4a Opcode enum generation + Stage 4b derive.Eq / derive.Format + shared VM view state.

import std.derive
import std.runtime
import src.jit
import src.nursery
import src.opgen
import src.specs

gen opgen.EmitOpcodes(specs.OpSpecs)
gen derive.Eq(Opcode)
gen derive.Format(Opcode)

// TraceView is a 16-byte plain view struct passed by value across $pnone tail calls.
export plain view struct TraceView {
    export mode: u64
    export checksum: u64
}

export struct StepRes {
    export pc: int
    export done: bool
    export checksum: u64
}

export linear mut view struct VmCtx {
    export nursery: nursery.Nursery
    export jit: jit.JitEngine
    export arena: &Arena
    export roots: &runtime.RootScope
    export r0: &runtime.Root[u64]
    export r1: &runtime.Root[u64]
    export r2: &runtime.Root[u64]
    export r3: &runtime.Root[u64]
    export r4: &runtime.Root[u64]
    export r5: &runtime.Root[u64]
    export steps: int
    export jit_calls: int
    export jit_faults: u64
    export str_hash: u64
    export re_hash: u64
    export poisoned_addrs: [8]u64
    export poisoned_n: int
    export op_fmt_hash: u64
}

export VmCtx.Free(self) {
    VmCtx(
        nursery,
        jit,
        arena: _,
        roots: _,
        r0: _,
        r1: _,
        r2: _,
        r3: _,
        r4: _,
        r5: _,
        steps: _,
        jit_calls: _,
        jit_faults: _,
        str_hash: _,
        re_hash: _,
        poisoned_addrs: _,
        poisoned_n: _,
        op_fmt_hash: _,
    ) := self
    nursery.Free()
    jit.Free()
}

export VmCtx.AllocInSlot(mut self, slot: int, kind: u32, payload: []u8, hash32: u32): u64 {
    match slot {
        0 { return self.nursery.AllocInto(self.roots, self.r0, kind, payload, hash32) }
        1 { return self.nursery.AllocInto(self.roots, self.r1, kind, payload, hash32) }
        2 { return self.nursery.AllocInto(self.roots, self.r2, kind, payload, hash32) }
        3 { return self.nursery.AllocInto(self.roots, self.r3, kind, payload, hash32) }
        4 { return self.nursery.AllocInto(self.roots, self.r4, kind, payload, hash32) }
        _ { return self.nursery.AllocInto(self.roots, self.r5, kind, payload, hash32) }
    }
}

export VmCtx.ReadSlotBytes(&self, slot: int, a: &Arena): OutOfMemory!(kind: u32, hash32: u32, bytes: []u8) from a {
    match slot {
        0 { return try self.nursery.ReadBytes(self.r0, a) }
        1 { return try self.nursery.ReadBytes(self.r1, a) }
        2 { return try self.nursery.ReadBytes(self.r2, a) }
        3 { return try self.nursery.ReadBytes(self.r3, a) }
        4 { return try self.nursery.ReadBytes(self.r4, a) }
        _ { return try self.nursery.ReadBytes(self.r5, a) }
    }
}

export VmCtx.VerifySlot(&self, slot: int): u64 {
    match slot {
        0 { return self.nursery.VerifyHandle(self.r0) }
        1 { return self.nursery.VerifyHandle(self.r1) }
        2 { return self.nursery.VerifyHandle(self.r2) }
        3 { return self.nursery.VerifyHandle(self.r3) }
        4 { return self.nursery.VerifyHandle(self.r4) }
        _ { return self.nursery.VerifyHandle(self.r5) }
    }
}

export VmCtx.GetSlot(&self, slot: int): u64 {
    match slot {
        0 { return (*self.r0).Get() }
        1 { return (*self.r1).Get() }
        2 { return (*self.r2).Get() }
        3 { return (*self.r3).Get() }
        4 { return (*self.r4).Get() }
        _ { return (*self.r5).Get() }
    }
}

export type HandlerFn = fn(int, []u8, mut []u64, mut VmCtx, &TraceView, u64): StepRes

export Mix64(h: u64, v: u64): u64 {
    return ((h ^ v) *% 0x9E37_79B9_7F4A_7C15) ^ (v >> 17)
}

export MixBytes(h: u64, bs: []u8): u64 {
    var acc := h
    for b in bs {
        acc = (acc ^ u64(b)) *% 1099511628211
    }
    return acc
}

// Each bytecode instruction is fixed 6 bytes: [op: u8, a: u8, b: u8, c: u8, lo: u8, hi: u8]
export const InsnBytes: int = 6

export DecodeInsn(code: []u8, pc: int): (op: Opcode, next_pc: int) {
    b0 := code[pc]
    a := code[pc + 1]
    b := code[pc + 2]
    c := code[pc + 3]
    u16val := Trunc[u16](u16(code[pc + 4]) | (u16(code[pc + 5]) << 8))
    u32val := u32(b) | (u32(c) << 8) | (u32(code[pc + 4]) << 16) | (u32(code[pc + 5]) << 24)
    i32val := Trunc[i32](u32val)
    np := pc + InsnBytes
    op := match b0 {
        0 { Opcode.Halt }
        1 { Opcode.LoadImm(dst: a, imm: i32val) }
        2 { Opcode.Move(dst: a, src: b) }
        3 { Opcode.Add(dst: a, lhs: b, rhs: c) }
        4 { Opcode.Sub(dst: a, lhs: b, rhs: c) }
        5 { Opcode.Mul(dst: a, lhs: b, rhs: c) }
        6 { Opcode.AllocWtf8(dst: a, idx: u16val) }
        7 { Opcode.NormWtf8(dst: a, lhs: b, rhs: c) }
        8 { Opcode.CompileRe(dst: a, idx: u16val) }
        9 { Opcode.ExecRe(dst: a, lhs: b, rhs: c) }
        10 { Opcode.GcVerify(dst: a, idx: u16val) }
        11 { Opcode.Jump(target: u16val) }
        12 { Opcode.JumpIfLt(lhs: a, rhs: b, target: u16val) }
        13 { Opcode.LoopStep(dst: a, idx: u16val) }
        14 { Opcode.CallRec(dst: a, src: b) }
        _ { Opcode.JitTier(dst: a, idx: u16val) }
    }
    return (op: op, next_pc: np)
}
