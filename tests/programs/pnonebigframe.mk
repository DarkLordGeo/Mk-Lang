// Why: an optimized build gives the handlers of a const dispatch table a
// register-only calling convention that can carry up to twelve integer
// arguments in registers. A handler that calls a helper with a large stack
// frame gets that frame (and its stack probe) once release inlines the
// helper, and the probe or the stack-check call may use a register that
// holds an argument.
//
// What: threaded interpreters of twelve, eleven and ten integer arguments,
// whose Mix handlers call Fill (a 64 KiB frame) before they dispatch on.
// Every argument feeds the printed checksums, so dev (no register-only
// convention) and release must print the same lines.
//
// How: Main starts each machine at its Step handler; Step reads the next
// opcode from Code, Add bumps every argument, Mix adds Fill's sum to the
// first argument and passes the others on, and Halt folds every argument
// into one checksum.

const Code: [8]u8 = [1, 2, 1, 2, 2, 1, 1, 3]

// Fill sums a 64 KiB frame filled from seed and read by a run-time index.
Fill(seed: int): int {
    var buf: [8192]int = [0; 8192]
    for i in 0..8192 {
        buf[i] = i *% seed
    }
    var s := 0
    for i in 0..8192 {
        s = s +% buf[(i * 7 + seed) % 8192]
    }
    return s
}

Step12(pc: int, a: int, b: int, c: int, d: int, e: int, f: int, g: int, h: int, i: int, j: int, k: int): int {
    become Ops12[Code[pc]](pc, a, b, c, d, e, f, g, h, i, j, k)
}

Add12(pc: int, a: int, b: int, c: int, d: int, e: int, f: int, g: int, h: int, i: int, j: int, k: int): int {
    become Ops12[0](pc + 1, a + 1, b + 2, c + 3, d + 4, e + 5, f + 6, g + 7, h + 8, i + 9, j + 10, k + 11)
}

Mix12(pc: int, a: int, b: int, c: int, d: int, e: int, f: int, g: int, h: int, i: int, j: int, k: int): int {
    s := Fill(pc + 7)
    become Ops12[0](pc + 1, a +% s, b, c, d, e, f, g, h, i, j, k)
}

Halt12(pc: int, a: int, b: int, c: int, d: int, e: int, f: int, g: int, h: int, i: int, j: int, k: int): int {
    return pc + a + 3 * b + 5 * c + 7 * d + 11 * e + 13 * f + 17 * g + 19 * h + 23 * i + 29 * j + 31 * k
}

const Ops12: [4]fn(int, int, int, int, int, int, int, int, int, int, int, int): int = [Step12, Add12, Mix12, Halt12]

Step11(pc: int, a: int, b: int, c: int, d: int, e: int, f: int, g: int, h: int, i: int, j: int): int {
    become Ops11[Code[pc]](pc, a, b, c, d, e, f, g, h, i, j)
}

Add11(pc: int, a: int, b: int, c: int, d: int, e: int, f: int, g: int, h: int, i: int, j: int): int {
    become Ops11[0](pc + 1, a + 1, b + 2, c + 3, d + 4, e + 5, f + 6, g + 7, h + 8, i + 9, j + 10)
}

Mix11(pc: int, a: int, b: int, c: int, d: int, e: int, f: int, g: int, h: int, i: int, j: int): int {
    s := Fill(pc + 3)
    become Ops11[0](pc + 1, a +% s, b, c, d, e, f, g, h, i, j)
}

Halt11(pc: int, a: int, b: int, c: int, d: int, e: int, f: int, g: int, h: int, i: int, j: int): int {
    return pc + a + 3 * b + 5 * c + 7 * d + 11 * e + 13 * f + 17 * g + 19 * h + 23 * i + 29 * j
}

const Ops11: [4]fn(int, int, int, int, int, int, int, int, int, int, int): int = [Step11, Add11, Mix11, Halt11]

Step10(pc: int, a: int, b: int, c: int, d: int, e: int, f: int, g: int, h: int, i: int): int {
    become Ops10[Code[pc]](pc, a, b, c, d, e, f, g, h, i)
}

Add10(pc: int, a: int, b: int, c: int, d: int, e: int, f: int, g: int, h: int, i: int): int {
    become Ops10[0](pc + 1, a + 1, b + 2, c + 3, d + 4, e + 5, f + 6, g + 7, h + 8, i + 9)
}

Mix10(pc: int, a: int, b: int, c: int, d: int, e: int, f: int, g: int, h: int, i: int): int {
    s := Fill(pc + 5)
    become Ops10[0](pc + 1, a +% s, b, c, d, e, f, g, h, i)
}

Halt10(pc: int, a: int, b: int, c: int, d: int, e: int, f: int, g: int, h: int, i: int): int {
    return pc + a + 3 * b + 5 * c + 7 * d + 11 * e + 13 * f + 17 * g + 19 * h + 23 * i
}

const Ops10: [4]fn(int, int, int, int, int, int, int, int, int, int): int = [Step10, Add10, Mix10, Halt10]

export Main(sys: &System): WriteError!void {
    k := sys.args.Len()
    try sys.Print("{n}\n", (n: Step12(0, k, k, k, k, k, k, k, k, k, k, k)))
    try sys.Print("{n}\n", (n: Step11(0, k, k, k, k, k, k, k, k, k, k)))
    try sys.Print("{n}\n", (n: Step10(0, k, k, k, k, k, k, k, k, k)))
}
