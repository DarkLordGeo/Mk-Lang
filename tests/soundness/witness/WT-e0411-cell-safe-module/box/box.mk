// Why: a cell is judged by its declaration alone, whatever modules pkg.mk
// lets use unsafe code.
//
// What: Locked, an AtomicBool beside an inline ?T, with Busy.
//
// How: this module is not listed in unsafe_modules; Locked's fields are
// exported, so the caller takes it apart without unsafe code.

import std.atomic

export struct Locked[T] {
    export busy: atomic.AtomicBool
    export v: ?T
}

export Locked[T].Busy(&self): bool {
    return self.busy.Load()
}
