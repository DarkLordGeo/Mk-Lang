// Mini-LuxJS Crucible VM entrypoint combining Stage 4a/4b codegen, cross-module
// $pnone dispatch, moving nursery GC with 0xDEADBEEF poison + RootScope, WTF-8,
// ecmaregex, and W^X x86-64 JIT tier-up with AddFaultFilter / RemoveFaultFilter.

import std.runtime
import src.jit
import src.nursery
import src.opcodes
import src.ops_ctrl

PushInsn(code: mut List[u8], op: u8, a: u8, b: u8, c: u8, u16v: u16) {
    code.Push(op).Must()
    code.Push(a).Must()
    code.Push(b).Must()
    code.Push(c).Must()
    code.Push(Trunc[u8](u16v & 0xFF)).Must()
    code.Push(Trunc[u8]((u16v >> 8) & 0xFF)).Must()
}

PushLoadImm(code: mut List[u8], dst: u8, imm: i32) {
    u := Trunc[u32](imm)
    code.Push(1).Must()
    code.Push(dst).Must()
    code.Push(Trunc[u8](u & 0xFF)).Must()
    code.Push(Trunc[u8]((u >> 8) & 0xFF)).Must()
    code.Push(Trunc[u8]((u >> 16) & 0xFF)).Must()
    code.Push(Trunc[u8]((u >> 24) & 0xFF)).Must()
}

RefJitLoop(count: u64, factor: u64, xor_imm: u64, bonus: u64): u64 {
    var acc := bonus
    for i in u64(0)..count {
        acc +%= (i *% factor) ^ xor_imm
    }
    return acc
}

BuildProgram(a: &Arena): []u8 from a {
    var bc := List[u8].New(a)
    // 0: LoadImm r6 = 10
    PushLoadImm(mut bc, 6, 10)
    // 1: LoadImm r7 = 32
    PushLoadImm(mut bc, 7, 32)
    // 2: Add r8 = r6 + r7 (42)
    PushInsn(mut bc, 3, 8, 6, 7, 0)
    // 3: Move r9 = r8 (42)
    PushInsn(mut bc, 2, 9, 8, 0, 0)
    // 4: Sub r10 = r9 - r6 (32)
    PushInsn(mut bc, 4, 10, 9, 6, 0)
    // 5: Mul r11 = r10 * r6 (320)
    PushInsn(mut bc, 5, 11, 10, 6, 0)
    // 6: CallRec r12 = Recurse(r11)
    PushInsn(mut bc, 14, 12, 11, 0, 0)

    // Nursery allocations 1..3 (strings), 4 (GC #1), 5..7, 8 (GC #2), 9..11, 12 (GC #3)!
    // 7: AllocWtf8 slot 0 <- sample 0 (cafe + combining acute + lone surrogate)
    PushInsn(mut bc, 6, 0, 0, 0, 0)
    // 8: AllocWtf8 slot 1 <- sample 1 (fullwidth JS + surrogate pair + lone low + combining)
    PushInsn(mut bc, 6, 1, 0, 0, 1)
    // 9: AllocWtf8 slot 2 <- sample 2 ("JS_é_42")
    PushInsn(mut bc, 6, 2, 0, 0, 2)
    // 10: NormWtf8 slot 3 <- NFC(slot 0) -- 4th alloc triggers GC #1!
    PushInsn(mut bc, 7, 3, 0, 0, 0)
    // 11: NormWtf8 slot 4 <- NFKC(slot 1) -- 5th alloc
    PushInsn(mut bc, 7, 4, 1, 2, 0)
    // 12: NormWtf8 slot 5 <- NFD(slot 0) -- 6th alloc
    PushInsn(mut bc, 7, 5, 0, 1, 0)
    // 13: CompileRe slot 4 <- pattern 0 (named capture + alt) -- 7th alloc
    PushInsn(mut bc, 8, 4, 0, 0, 0)
    // 14: CompileRe slot 5 <- pattern 1 (lookbehind + lookahead) -- 8th alloc triggers GC #2!
    PushInsn(mut bc, 8, 5, 0, 0, 1)
    // 15: ExecRe r13 <- re(slot 5) on str(slot 2)
    PushInsn(mut bc, 9, 13, 5, 2, 0)
    // 16: AllocWtf8 slot 0 <- sample 3 (multi-combining + lone surrogate) -- 9th alloc
    PushInsn(mut bc, 6, 0, 0, 0, 3)
    // 17: CompileRe slot 5 <- pattern 2 (ES2024 v-mode intersection) -- 10th alloc
    PushInsn(mut bc, 8, 5, 0, 0, 2)
    // 18: ExecRe r14 <- re(slot 5) on str(slot 0)
    PushInsn(mut bc, 9, 14, 5, 0, 0)
    // 19: GcVerify r15
    PushInsn(mut bc, 10, 15, 0, 0, 7)

    // Hot bytecode loop (instructions 20..23): counts r6 from 0 up to r7 (12 iterations)
    // 20: LoadImm r6 = 0
    PushLoadImm(mut bc, 6, 0)
    // 21: LoadImm r7 = 12
    PushLoadImm(mut bc, 7, 12)
    // 22: LoopStep r8 += 3
    PushInsn(mut bc, 13, 8, 0, 0, 3)
    // 23: LoopStep r6 += 1
    PushInsn(mut bc, 13, 6, 0, 0, 1)
    // 24: JumpIfLt r6 < r7 -> insn 22
    PushInsn(mut bc, 12, 6, 7, 0, 22)

    // Tier-up hot loops into x86-64 JIT via EditRange(0, ps) and EditRange(ps, ps)!
    // 25: LoadImm r13 = 100 (count)
    PushLoadImm(mut bc, 13, 100)
    // 26: JitTier r13, tier=1 | (factor=9 << 2) -> idx = (9 << 2) | 1 = 37
    PushInsn(mut bc, 15, 13, 0, 0, 37)
    // 27: LoadImm r14 = 250 (count)
    PushLoadImm(mut bc, 14, 250)
    // 28: JitTier r14, tier=2 | (factor=13 << 2) -> idx = (13 << 2) | 2 = 54
    PushInsn(mut bc, 15, 14, 0, 0, 54)
    // 29: Jump -> insn 31 (skips dead insn 30)
    PushInsn(mut bc, 11, 0, 0, 0, 31)
    // 30: LoadImm r8 = 99999 (skipped)
    PushLoadImm(mut bc, 8, 99999)
    // 31: Halt
    PushInsn(mut bc, 0, 0, 0, 0, 0)
    return bc.Done()[..]
}

export Main(sys: &System): WriteError!void {
    var rs := runtime.RootScope.New()
    defer rs.Free()
    var r0 := rs.Push(u64(0))
    defer r0.Pop()
    var r1 := rs.Push(u64(0))
    defer r1.Pop()
    var r2 := rs.Push(u64(0))
    defer r2.Pop()
    var r3 := rs.Push(u64(0))
    defer r3.Pop()
    var r4 := rs.Push(u64(0))
    defer r4.Pop()
    var r5 := rs.Push(u64(0))
    defer r5.Pop()

    var ctx := opcodes.VmCtx(
        nursery: nursery.Nursery.New(),
        jit: jit.JitEngine.New(),
        arena: sys.arena,
        roots: &rs,
        r0: &r0,
        r1: &r1,
        r2: &r2,
        r3: &r3,
        r4: &r4,
        r5: &r5,
        steps: 0,
        jit_calls: 0,
        jit_faults: 0,
        str_hash: 0x1234_5678_9ABC_DEF0,
        re_hash: 0x0FED_CBA9_8765_4321,
        poisoned_addrs: [0; 8],
        poisoned_n: 0,
        op_fmt_hash: 0x55AA_55AA_55AA_55AA,
    )
    defer ctx.Free()

    code := BuildProgram(sys.arena)
    var regs: [16]u64 = [0; 16]

    // Verify Stage 4b derive.Eq and derive.Format on Stage 4a generated Opcode.
    d0 := opcodes.DecodeInsn(code, 0)
    d1 := opcodes.DecodeInsn(code, 0)
    d2 := opcodes.DecodeInsn(code, opcodes.InsnBytes)
    if !d0.op.Eq(&d1.op) || d0.op.Eq(&d2.op) {
        Panic("crucible_jsvm: derive.Eq mismatch on generated Opcode")
    }
    var fmt_t := Text.New(sys.arena)
    var fmt_w := fmt_t.Writer()
    Print(mut fmt_w, "{a}|{b}", (a: d0.op, b: d2.op)) else {}
    ctx.op_fmt_hash = opcodes.MixBytes(ctx.op_fmt_hash, fmt_t.Str().AsBytes())

    var pc := 0
    tv := opcodes.TraceView(mode: 1, checksum: 0xCBF2_9CE4_8422_2325)
    var acc := tv.checksum
    for {
        res := ops_ctrl.RunStep(pc, code, mut regs[..], mut ctx, &tv, acc)
        pc = res.pc
        acc = res.checksum
        if res.done {
            break
        }
    }

    // Verify JIT tier-1 and tier-2 matched reference loop + faulted cleanly.
    want_t1 := RefJitLoop(100, 9, 0x5A, 37)
    want_t2 := RefJitLoop(250, 13, 0x3C, 19)
    if regs[13] != want_t1 || regs[14] != want_t2 {
        Panic("crucible_jsvm: JIT loop mismatch")
    }
    if ctx.jit_faults != 2 || jit.JitFaultTotal() != 2 {
        Panic("crucible_jsvm: expected 2 JIT fault filter hits")
    }
    st := ctx.nursery.Stats()
    if st.gc_count < 2 || st.relocated == 0 || st.poison_verified != st.gc_count {
        Panic("crucible_jsvm: nursery GC relocation or poison check failed")
    }

    var final_cs: u64 = acc
    final_cs = opcodes.Mix64(final_cs, regs[8])
    final_cs = opcodes.Mix64(final_cs, regs[11])
    final_cs = opcodes.Mix64(final_cs, regs[12])
    final_cs = opcodes.Mix64(final_cs, regs[13])
    final_cs = opcodes.Mix64(final_cs, regs[14])
    final_cs = opcodes.Mix64(final_cs, regs[15])
    final_cs = opcodes.Mix64(final_cs, ctx.str_hash)
    final_cs = opcodes.Mix64(final_cs, ctx.re_hash)
    final_cs = opcodes.Mix64(final_cs, ctx.op_fmt_hash)
    final_cs = opcodes.Mix64(final_cs, Cast[u64](ctx.steps))
    final_cs = opcodes.Mix64(final_cs, Cast[u64](st.gc_count))
    final_cs = opcodes.Mix64(final_cs, Cast[u64](st.relocated))
    final_cs = opcodes.Mix64(final_cs, ctx.jit_faults)

    try sys.Print("CHECKSUM={cs:016x}\n", (cs: final_cs))
}
