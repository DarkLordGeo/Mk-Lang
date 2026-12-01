// Module 3 of 3 bytecode handler modules: control flow, recursive calls, JIT tier-up (11..15),
// and the exported `$pnone` `become` dispatch table `Handlers`.

import std.runtime
import src.opcodes
import src.ops_arith
import src.ops_heap

// Zero-annotation private recursive helper with RootScope shadow stack frames.
RecurseRooted(rs: &runtime.RootScope, val: u64, depth: int): u64 {
    if depth <= 0 {
        return val
    }
    var r := rs.Push(val ^ Cast[u64](depth))
    defer r.Pop()
    sub := RecurseRooted(rs, val +% Cast[u64](depth * 7), depth - 1)
    return sub ^ r.Get()
}

DispatchAll(next_pc: int, code: []u8, regs: mut []u64, ctx: mut opcodes.VmCtx, tv: &opcodes.TraceView, acc: u64): opcodes.StepRes {
    if next_pc >= code.Len() {
        return opcodes.StepRes(pc: next_pc, done: true, checksum: acc)
    }
    op := code[next_pc]
    become Handlers[int(op)](next_pc, code, regs, ctx, tv, acc)
}

export OpJump(pc: int, code: []u8, regs: mut []u64, ctx: mut opcodes.VmCtx, tv: &opcodes.TraceView, acc: u64): opcodes.StepRes {
    dec := opcodes.DecodeInsn(code, pc)
    ctx.steps += 1
    var npc := dec.next_pc
    match dec.op {
        .Jump(target) { npc = int(target) * opcodes.InsnBytes }
        _ {}
    }
    become DispatchAll(npc, code, regs, ctx, tv, acc)
}

export OpJumpIfLt(pc: int, code: []u8, regs: mut []u64, ctx: mut opcodes.VmCtx, tv: &opcodes.TraceView, acc: u64): opcodes.StepRes {
    dec := opcodes.DecodeInsn(code, pc)
    ctx.steps += 1
    var npc := dec.next_pc
    var cur := acc
    match dec.op, tv.mode {
        .JumpIfLt(lhs, rhs, target), m if m > 0 && regs[int(lhs)] < regs[int(rhs)] {
            npc = int(target) * opcodes.InsnBytes
            cur = opcodes.Mix64(cur, Cast[u64](npc))
        }
        _, _ {}
    }
    become DispatchAll(npc, code, regs, ctx, tv, cur)
}

export OpLoopStep(pc: int, code: []u8, regs: mut []u64, ctx: mut opcodes.VmCtx, tv: &opcodes.TraceView, acc: u64): opcodes.StepRes {
    dec := opcodes.DecodeInsn(code, pc)
    ctx.steps += 1
    var cur := acc
    match dec.op {
        .LoopStep(dst, idx) {
            regs[int(dst)] = regs[int(dst)] +% u64(idx)
            cur = opcodes.Mix64(cur, regs[int(dst)])
        }
        _ {}
    }
    become DispatchAll(dec.next_pc, code, regs, ctx, tv, cur)
}

export OpCallRec(pc: int, code: []u8, regs: mut []u64, ctx: mut opcodes.VmCtx, tv: &opcodes.TraceView, acc: u64): opcodes.StepRes {
    dec := opcodes.DecodeInsn(code, pc)
    ctx.steps += 1
    var cur := acc
    match dec.op {
        .CallRec(dst, src) {
            v := RecurseRooted(ctx.roots, regs[int(src)], 5)
            regs[int(dst)] = v
            cur = opcodes.Mix64(cur, v)
        }
        _ {}
    }
    become DispatchAll(dec.next_pc, code, regs, ctx, tv, cur)
}

export OpJitTier(pc: int, code: []u8, regs: mut []u64, ctx: mut opcodes.VmCtx, tv: &opcodes.TraceView, acc: u64): opcodes.StepRes {
    dec := opcodes.DecodeInsn(code, pc)
    ctx.steps += 1
    var cur := acc
    match dec.op {
        .JitTier(dst, idx) {
            tier := idx & 3
            cnt := regs[int(dst)]
            factor := u64(idx >> 2)
            jr := ctx.jit.RunTier(tier, cnt, factor)
            regs[int(dst)] = jr.val
            ctx.jit_calls += 1
            ctx.jit_faults += jr.faults
            cur = opcodes.Mix64(cur, jr.val ^ (jr.faults << 8))
        }
        _ {}
    }
    become DispatchAll(dec.next_pc, code, regs, ctx, tv, cur)
}

export const Handlers: [16]opcodes.HandlerFn = [
    ops_arith.OpHalt,
    ops_arith.OpLoadImm,
    ops_arith.OpMove,
    ops_arith.OpAdd,
    ops_arith.OpSub,
    ops_arith.OpMul,
    ops_heap.OpAllocWtf8,
    ops_heap.OpNormWtf8,
    ops_heap.OpCompileRe,
    ops_heap.OpExecRe,
    ops_heap.OpGcVerify,
    OpJump,
    OpJumpIfLt,
    OpLoopStep,
    OpCallRec,
    OpJitTier,
]

export RunStep(pc: int, code: []u8, regs: mut []u64, ctx: mut opcodes.VmCtx, tv: &opcodes.TraceView, acc: u64): opcodes.StepRes {
    if pc >= code.Len() {
        return opcodes.StepRes(pc: pc, done: true, checksum: acc)
    }
    become Handlers[int(code[pc])](pc, code, regs, ctx, tv, acc)
}
