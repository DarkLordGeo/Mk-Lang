// Module 2 of 3 bytecode handler modules: WTF-8 strings, ecmaregex, and moving nursery GC ops (6..10).

import ecmaregex
import std.text
import std.text.wtf8
import src.nursery
import src.opcodes
import src.ops_arith

// Zero-annotation private recursive helper hashing a byte slice deterministically.
HashRec(bs: []u8, i: int, acc: u32): u32 {
    if i >= bs.Len() {
        return acc
    }
    return HashRec(bs, i + 1, (acc *% 16777619) ^ u32(bs[i]))
}

BuildSampleWtf8(a: &Arena, idx: u16): wtf8.Wtf8 from a {
    // Mix valid UTF-8, NFD combining sequences, fullwidth compatibility chars, and unpaired surrogates.
    if idx == 0 {
        units := [u16(0x0063), u16(0x0061), u16(0x0066), u16(0x0065), u16(0x0301), u16(0xD83D), u16(0x0021)]
        return wtf8.FromUtf16(a, units[..]).Must()
    }
    if idx == 1 {
        units := [u16(0xFF2A), u16(0xFF33), u16(0x002D), u16(0xD83D), u16(0xDE00), u16(0xDC00), u16(0x0065), u16(0x0301)]
        return wtf8.FromUtf16(a, units[..]).Must()
    }
    if idx == 2 {
        units := [u16(0x004A), u16(0x0053), u16(0x005F), u16(0x00E9), u16(0x005F), u16(0x0034), u16(0x0032)]
        return wtf8.FromUtf16(a, units[..]).Must()
    }
    units := [u16(0x0061), u16(0x0300), u16(0x0316), u16(0xD800), u16(0x007A)]
    return wtf8.FromUtf16(a, units[..]).Must()
}

PatternFor(idx: u16): (pat: str, flags: str) {
    if idx == 0 {
        return (pat: "(?<tag>[a-z]+)(?<num>\\d+)|(?<tag>[A-Z]+)", flags: "u")
    }
    if idx == 1 {
        return (pat: "(?<=JS_).+?(?=_42)", flags: "u")
    }
    return (pat: "[[a-z]&&[a-f]]+", flags: "v")
}

DispatchHeapOrReturn(next_pc: int, code: []u8, regs: mut []u64, ctx: mut opcodes.VmCtx, tv: &opcodes.TraceView, acc: u64): opcodes.StepRes {
    if next_pc >= code.Len() {
        return opcodes.StepRes(pc: next_pc, done: true, checksum: acc)
    }
    op := code[next_pc]
    if op < 11 {
        become HeapTab[int(op)](next_pc, code, regs, ctx, tv, acc)
    }
    return opcodes.StepRes(pc: next_pc, done: false, checksum: acc)
}

export OpAllocWtf8(pc: int, code: []u8, regs: mut []u64, ctx: mut opcodes.VmCtx, tv: &opcodes.TraceView, acc: u64): opcodes.StepRes {
    dec := opcodes.DecodeInsn(code, pc)
    ctx.steps += 1
    var cur := acc
    match dec.op {
        .AllocWtf8(dst, idx) {
            slot := int(dst) % 6
            w := BuildSampleWtf8(ctx.arena, idx)
            h32 := HashRec(w.AsBytes(), 0, 2166136261)
            prev_addr := ctx.GetSlot(slot)
            if prev_addr != 0 && ctx.poisoned_n < 8 {
                // Remember pre-GC address when we might flip so GcVerify can check 0xDEADBEEF.
                ctx.poisoned_addrs[ctx.poisoned_n] = prev_addr
                ctx.poisoned_n += 1
            }
            addr := ctx.AllocInSlot(slot, nursery.KindWtf8, w.AsBytes(), h32)
            _ = addr
            // Read back volatile rooted slot after potential GC relocation.
            relocated := ctx.GetSlot(slot)
            regs[int(dst)] = relocated
            ctx.str_hash = opcodes.Mix64(ctx.str_hash, u64(h32))
            cur = opcodes.Mix64(cur, ctx.VerifySlot(slot))
        }
        _ {}
    }
    become DispatchHeapOrReturn(dec.next_pc, code, regs, ctx, tv, cur)
}

export OpNormWtf8(pc: int, code: []u8, regs: mut []u64, ctx: mut opcodes.VmCtx, tv: &opcodes.TraceView, acc: u64): opcodes.StepRes {
    dec := opcodes.DecodeInsn(code, pc)
    ctx.steps += 1
    var cur := acc
    match dec.op, tv.mode {
        .NormWtf8(dst, lhs, rhs), _ {
            src_slot := int(lhs) % 6
            dst_slot := int(dst) % 6
            raw_obj := ctx.ReadSlotBytes(src_slot, ctx.arena).Must()
            w := wtf8.Wtf8.From(raw_obj.bytes).Must()
            form := match rhs {
                0 { text.Form.Nfc }
                1 { text.Form.Nfd }
                2 { text.Form.Nfkc }
                _ { text.Form.Nfkd }
            }
            norm := wtf8.NormalizeWtf8(ctx.arena, w, form).Must()
            h32 := HashRec(norm.AsBytes(), 0, 2166136261)
            _ = ctx.AllocInSlot(dst_slot, nursery.KindWtf8, norm.AsBytes(), h32)
            regs[int(dst)] = ctx.GetSlot(dst_slot)
            ctx.str_hash = opcodes.Mix64(ctx.str_hash, u64(h32) ^ Cast[u64](norm.Utf16Len()))
            cur = opcodes.Mix64(cur, ctx.VerifySlot(dst_slot))
        }
        _, _ {}
    }
    become DispatchHeapOrReturn(dec.next_pc, code, regs, ctx, tv, cur)
}

export OpCompileRe(pc: int, code: []u8, regs: mut []u64, ctx: mut opcodes.VmCtx, tv: &opcodes.TraceView, acc: u64): opcodes.StepRes {
    dec := opcodes.DecodeInsn(code, pc)
    ctx.steps += 1
    var cur := acc
    match dec.op {
        .CompileRe(dst, idx) {
            slot := int(dst) % 6
            spec := PatternFor(idx)
            re := ecmaregex.Compile(ctx.arena, spec.pat, spec.flags).Must()
            // Store compiled pattern metadata on the moving nursery too.
            h32 := HashRec(spec.pat.AsBytes(), 0, Cast[u32](re.CaptureCount() + 17))
            _ = ctx.AllocInSlot(slot, nursery.KindRegex, spec.pat.AsBytes(), h32)
            regs[int(dst)] = Trunc[u64](idx)
            ctx.re_hash = opcodes.Mix64(ctx.re_hash, u64(h32))
            cur = opcodes.Mix64(cur, ctx.VerifySlot(slot))
        }
        _ {}
    }
    become DispatchHeapOrReturn(dec.next_pc, code, regs, ctx, tv, cur)
}

export OpExecRe(pc: int, code: []u8, regs: mut []u64, ctx: mut opcodes.VmCtx, tv: &opcodes.TraceView, acc: u64): opcodes.StepRes {
    dec := opcodes.DecodeInsn(code, pc)
    ctx.steps += 1
    var cur := acc
    match dec.op {
        .ExecRe(dst, lhs, rhs) {
            re_idx := Trunc[u16](regs[int(lhs)])
            str_slot := int(rhs) % 6
            // Verify regex nursery handle survived GC, then compile & execute against WTF-8 string.
            _ = ctx.VerifySlot(int(lhs) % 6)
            str_obj := ctx.ReadSlotBytes(str_slot, ctx.arena).Must()
            w := wtf8.Wtf8.From(str_obj.bytes).Must()
            spec := PatternFor(re_idx)
            re := ecmaregex.Compile(ctx.arena, spec.pat, spec.flags).Must()
            var m_score: u64 = 0
            if m := re.ExecWtf8(ctx.arena, w, 0).Must() {
                m_score = Cast[u64](m.byte_start * 100 + m.byte_end + 1)
                if ng := m.Named("tag") {
                    m_score ^= Cast[u64](ng.end - ng.start) << 16
                }
            }
            regs[int(dst)] = m_score
            ctx.re_hash = opcodes.Mix64(ctx.re_hash, m_score)
            cur = opcodes.Mix64(cur, m_score)
        }
        _ {}
    }
    become DispatchHeapOrReturn(dec.next_pc, code, regs, ctx, tv, cur)
}

export OpGcVerify(pc: int, code: []u8, regs: mut []u64, ctx: mut opcodes.VmCtx, tv: &opcodes.TraceView, acc: u64): opcodes.StepRes {
    dec := opcodes.DecodeInsn(code, pc)
    ctx.steps += 1
    var cur := acc
    match dec.op {
        .GcVerify(dst, idx) {
            st := ctx.nursery.Stats()
            // Verify every live rooted slot [0..4] is intact and not poisoned.
            var live_sig: u64 = 0
            for s in 0..5 {
                if ctx.GetSlot(s) != 0 {
                    live_sig = opcodes.Mix64(live_sig, ctx.VerifySlot(s))
                }
            }
            if !ctx.nursery.VerifyLastPoison() {
                Panic("crucible_jsvm: inactive nursery semispace missing 0xDEADBEEF poison")
            }
            regs[int(dst)] = Cast[u64](st.gc_count) * 1000 + Cast[u64](st.relocated) + u64(idx)
            cur = opcodes.Mix64(cur, live_sig ^ Cast[u64](st.poison_verified))
        }
        _ {}
    }
    become DispatchHeapOrReturn(dec.next_pc, code, regs, ctx, tv, cur)
}

const HeapTab: [11]opcodes.HandlerFn = [
    ops_arith.OpHalt,
    ops_arith.OpLoadImm,
    ops_arith.OpMove,
    ops_arith.OpAdd,
    ops_arith.OpSub,
    ops_arith.OpMul,
    OpAllocWtf8,
    OpNormWtf8,
    OpCompileRe,
    OpExecRe,
    OpGcVerify,
]
