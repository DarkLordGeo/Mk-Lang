// Why: the cross-module half of the pathed-store witness: the callees
// that store through a field path are exported from another module.
// What: Holder with a slice field that has its own depth-2 node, Sub and
// Outer for a borrow of a split local's field, and the two pathed stores.
// How: main.mk calls PutSlice on its own parameter and PutR on o.sub.

export struct Holder {
    export xs: []i32
    export n: i32
}

export PutSlice(s: []i32 into h.xs, h: mut Holder) {
    h.xs = s
}

export struct Sub {
    export r: &i32
}

export struct Outer {
    export a: &i32
    export sub: Sub
}

export PutR(x: &i32 into s.r, s: mut Sub) {
    s.r = x
}
