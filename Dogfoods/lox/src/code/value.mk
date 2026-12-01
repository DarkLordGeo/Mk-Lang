// Why: The VM moves values on every instruction, so a value must be small and
// plain.
//
// What: Value, ConstKey with its ordering KeyLess, and Constant.
//
// How: Anything larger than a number lives in the VM's object pool and the
// value holds its handle (Crafting Interpreters, chapter 18). Constants are
// keyed so that equal constants share one slot.

import std.derive
import std.mem

/// A heap object. Strings, functions, natives and lists are runs of the string space and the item space.
export enum Obj {
    Str(start: int, len: int)
    Fun(index: int, name: str)
    Native(index: int)
    Array(start: int, len: int, cap: int)
}

/// A garbage-collected slot value holding a mark epoch and an object payload.
export struct Object {
    export mark: u32
    export obj: Obj
}

/// A Lox value. Strings, functions, natives and lists are objects named by a handle.
export enum Value {
    Nil
    Bool(b: bool)
    Num(n: f64)
    Obj(h: mem.Handle[Object])
}

gen derive.Eq(Value)

/// Reports whether `v` is false in a condition: only `nil` and `false` are.
export Value.Falsey(self): bool {
    return match self {
        .Nil { true }
        .Bool(b) { !b }
        _ { false }
    }
}

/// The identity of a constant, so equal constants of one function share a slot. A number is
/// keyed by its bits, so 0 and -0 stay apart and every NaN payload is its own constant.
export enum ConstKey {
    Num(bits: u64)
    Str(text: str)
    Fun(index: int)
}

gen derive.Eq(ConstKey)
gen derive.Hash(ConstKey)
gen derive.Format(ConstKey)

/// A total order on keys: by variant, then by bits, text or index.
export KeyLess(a: &ConstKey, b: &ConstKey): bool {
    return match a, b {
        .Num(bits: x), .Num(bits: y) { *x < *y }
        .Num, _ { true }
        .Str(text: x), .Str(text: y) { *x < *y }
        .Str, .Fun { true }
        .Fun(index: x), .Fun(index: y) { *x < *y }
        _, _ { false }
    }
}

NumBits(k: &ConstKey): ?u64 {
    match k {
        .Num(bits) { return some(*bits) }
        _ { return none }
    }
}

/// A constant of a function. `object` caches the object made for a string or function
/// constant the first time it is loaded, so a loop that loads it makes one object; the VM
/// stores into it through a shared reference while the code is running.
export struct Constant {
    export key: ConstKey
    export object: Cell[?Value]
}
