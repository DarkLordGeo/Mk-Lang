// A cell by its declaration: an atomic word beside an inline ?T. This module
// is not listed in unsafe_modules, and the verdict on a by-value Locked does
// not depend on that.
import std.atomic

export struct Locked[T] {
    export busy: atomic.AtomicBool
    export v: ?T
}

export Locked[T].Busy(&self): bool {
    return self.busy.Load()
}
