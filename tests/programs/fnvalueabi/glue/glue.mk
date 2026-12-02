// Why: every function here holds inline asm, so its pack is emitted by
// LLVM under --backend=native too, while lib's functions it uses as values
// are defined and called directly in natively emitted packs.
// What: H (used as a value by app), ByArgument (passes lib.F to lib.Apply),
// ByArray (holds lib.G and lib.F in an array) and ByStruct (holds
// lib.Rec[u16], whose body lib.Rec[i16] shares, in a struct field).
// How: each result goes through lib.Sum, so a caller and a definition that
// disagree on the ABI change the printed line.
import lib

struct Holder {
    n: int
    f: fn(lib.Pair, int): lib.Trio
}

export H(x: lib.Pair): lib.Trio {
    unsafe "an empty asm keeps this pack out of the native backend" {
        asm("", options(nostack, preserves_flags))
    }
    return lib.Trio(a: x.a * 2, b: x.b + 11, c: 3)
}

export ByArgument(x: lib.Pair): int {
    unsafe "an empty asm keeps this pack out of the native backend" {
        asm("", options(nostack, preserves_flags))
    }
    return lib.Sum(lib.Apply(lib.F, x))
}

export ByArray(x: lib.Pair, i: int): int {
    unsafe "an empty asm keeps this pack out of the native backend" {
        asm("", options(nostack, preserves_flags))
    }
    tbl := [lib.G, lib.F]
    return lib.Sum(tbl[i](x))
}

export ByStruct(x: lib.Pair): int {
    unsafe "an empty asm keeps this pack out of the native backend" {
        asm("", options(nostack, preserves_flags))
    }
    h := Holder(n: 2, f: lib.Rec[u16])
    return lib.Sum(h.f(x, h.n))
}
