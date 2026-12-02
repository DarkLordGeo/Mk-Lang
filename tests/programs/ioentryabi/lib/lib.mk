// Why: Kill returns IoResult, a three-word struct the internal ABI returns
// in registers and the C ABI through a hidden pointer, so a caller and a
// definition that disagree on the ABI print garbage.
// What: Kill, the prockill entry of ops.Table.
// How: nothing here forces the LLVM backend, so under --backend=native
// lib's pack is emitted natively; only ops.Table's data uses Kill as a value.
import std.runtime

export Kill(io: Io, h: uint): runtime.IoResult {
    return runtime.IoResult(value: Cast[i64](h) * 3 + 2, err: runtime.SysErr.None, os: Cast[i64](h) + 40)
}
