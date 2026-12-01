// Bytecode instruction specifications for Stage 4a Opcode enum generation.

export struct OpSpec {
    export name: str
    export code: u8
    export shape: u8
}

// Shape codes:
// 0: empty (Halt)
// 1: dst: u8, imm: i32
// 2: dst: u8, src: u8
// 3: dst: u8, lhs: u8, rhs: u8
// 4: dst: u8, idx: u16
// 5: target: u16
// 6: lhs: u8, rhs: u8, target: u16
export const OpSpecs: [16]OpSpec = [
    OpSpec(name: "Halt", code: 0, shape: 0),
    OpSpec(name: "LoadImm", code: 1, shape: 1),
    OpSpec(name: "Move", code: 2, shape: 2),
    OpSpec(name: "Add", code: 3, shape: 3),
    OpSpec(name: "Sub", code: 4, shape: 3),
    OpSpec(name: "Mul", code: 5, shape: 3),
    OpSpec(name: "AllocWtf8", code: 6, shape: 4),
    OpSpec(name: "NormWtf8", code: 7, shape: 3),
    OpSpec(name: "CompileRe", code: 8, shape: 4),
    OpSpec(name: "ExecRe", code: 9, shape: 3),
    OpSpec(name: "GcVerify", code: 10, shape: 4),
    OpSpec(name: "Jump", code: 11, shape: 5),
    OpSpec(name: "JumpIfLt", code: 12, shape: 6),
    OpSpec(name: "LoopStep", code: 13, shape: 4),
    OpSpec(name: "CallRec", code: 14, shape: 2),
    OpSpec(name: "JitTier", code: 15, shape: 4),
]
