// Module 1 of 3 bytecode handler modules: arithmetic and register ops (0..5).
// Uses multi-scrutinee match, | bindings, match guards, and zero-annotation private recursive helpers.

import src.opcodes

// Zero-annotation private recursive helper (BoundarySummary infers `from` on a/b).
PickAccRec(a: &u64, b: &u64, depth: int): &u64 {
    if depth <= 0 {
        return a
    }
    return PickAccRec(b, a, depth - 1)
}

// Zero-annotation private recursive helper storing into mut ref.
MixTraceRec(dst: mut u64, src: &u64, n: int) {
    if n <= 0 {
        return
    }
    *dst = opcodes.Mix64(*dst, *src +% Cast[u64](n))
    MixTraceRec(dst, src, n - 1)
}

StepArith(ins: opcodes.Opcode, mode: u64, regs: mut []u64, acc: mut u64): bool {
    // Multi-scrutinee match with `|` bindings and guards.
    match ins, mode {
        .Add(dst, lhs, rhs) | .Sub(dst, lhs, rhs), 1 if lhs == rhs {
            l := regs[int(lhs)]
            r := regs[int(rhs)]
            res := if ins.Eq(&opcodes.Opcode.Add(dst: dst, lhs: lhs, rhs: rhs)) { l +% r } else { l -% r }
            regs[int(dst)] = res
            *acc = opcodes.Mix64(*acc, res ^ 0xA1)
            return true
        }
        .Add(dst, lhs, rhs), _ {
            res := regs[int(lhs)] +% regs[int(rhs)]
            regs[int(dst)] = res
            *acc = opcodes.Mix64(*acc, res)
            return true
        }
        .Sub(dst, lhs, rhs), _ {
            res := regs[int(lhs)] -% regs[int(rhs)]
            regs[int(dst)] = res
            *acc = opcodes.Mix64(*acc, res)
            return true
        }
        .Mul(dst, lhs, rhs: _) | .Move(dst, src: lhs), m if m > 0 {
            rhs_val := match ins {
                .Mul(dst: _, lhs: _, rhs: r) { regs[int(r)] }
                _ { u64(1) }
            }
            res := regs[int(lhs)] *% rhs_val
            regs[int(dst)] = res
            MixTraceRec(acc, PickAccRec(&res, &regs[int(lhs)], 3), 2)
            return true
        }
        .LoadImm(dst, imm), _ {
            regs[int(dst)] = Trunc[u64](i64(imm))
            *acc = opcodes.Mix64(*acc, regs[int(dst)])
            return true
        }
        _, _ {
            return false
        }
    }
}

DispatchOrReturn(next_pc: int, code: []u8, regs: mut []u64, ctx: mut opcodes.VmCtx, tv: &opcodes.TraceView, acc: u64): opcodes.StepRes {
    if next_pc >= code.Len() {
        return opcodes.StepRes(pc: next_pc, done: true, checksum: acc)
    }
    op := code[next_pc]
    if op < 6 {
        become ArithTab[int(op)](next_pc, code, regs, ctx, tv, acc)
    }
    return opcodes.StepRes(pc: next_pc, done: false, checksum: acc)
}

export OpHalt(pc: int, code: []u8, regs: mut []u64, ctx: mut opcodes.VmCtx, tv: &opcodes.TraceView, acc: u64): opcodes.StepRes {
    _ = code
    _ = regs
    _ = tv
    ctx.steps += 1
    var t := Text.New(ctx.arena)
    var w := t.Writer()
    op := opcodes.Opcode.Halt
    Print(mut w, "{op}", (op)) else {}
    ctx.op_fmt_hash = opcodes.MixBytes(ctx.op_fmt_hash, t.Str().AsBytes())
    return opcodes.StepRes(pc: pc, done: true, checksum: acc)
}

export OpLoadImm(pc: int, code: []u8, regs: mut []u64, ctx: mut opcodes.VmCtx, tv: &opcodes.TraceView, acc: u64): opcodes.StepRes {
    dec := opcodes.DecodeInsn(code, pc)
    ctx.steps += 1
    var cur := acc
    _ = StepArith(dec.op, tv.mode, regs, mut cur)
    become DispatchOrReturn(dec.next_pc, code, regs, ctx, tv, cur)
}

export OpMove(pc: int, code: []u8, regs: mut []u64, ctx: mut opcodes.VmCtx, tv: &opcodes.TraceView, acc: u64): opcodes.StepRes {
    dec := opcodes.DecodeInsn(code, pc)
    ctx.steps += 1
    var cur := acc
    _ = StepArith(dec.op, tv.mode, regs, mut cur)
    become DispatchOrReturn(dec.next_pc, code, regs, ctx, tv, cur)
}

export OpAdd(pc: int, code: []u8, regs: mut []u64, ctx: mut opcodes.VmCtx, tv: &opcodes.TraceView, acc: u64): opcodes.StepRes {
    dec := opcodes.DecodeInsn(code, pc)
    ctx.steps += 1
    var cur := acc
    _ = StepArith(dec.op, tv.mode, regs, mut cur)
    become DispatchOrReturn(dec.next_pc, code, regs, ctx, tv, cur)
}

export OpSub(pc: int, code: []u8, regs: mut []u64, ctx: mut opcodes.VmCtx, tv: &opcodes.TraceView, acc: u64): opcodes.StepRes {
    dec := opcodes.DecodeInsn(code, pc)
    ctx.steps += 1
    var cur := acc
    _ = StepArith(dec.op, tv.mode, regs, mut cur)
    become DispatchOrReturn(dec.next_pc, code, regs, ctx, tv, cur)
}

export OpMul(pc: int, code: []u8, regs: mut []u64, ctx: mut opcodes.VmCtx, tv: &opcodes.TraceView, acc: u64): opcodes.StepRes {
    dec := opcodes.DecodeInsn(code, pc)
    ctx.steps += 1
    var cur := acc
    _ = StepArith(dec.op, tv.mode, regs, mut cur)
    become DispatchOrReturn(dec.next_pc, code, regs, ctx, tv, cur)
}

const ArithTab: [6]opcodes.HandlerFn = [OpHalt, OpLoadImm, OpMove, OpAdd, OpSub, OpMul]
