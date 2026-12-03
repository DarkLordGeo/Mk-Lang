// verdict: reject E0503 E0505
// Why: a std view is walked through its type arguments: a Box of an opaque type is opaque.
// What: Next returns b.Ref().Get[H]() of the Box h.nx points at, which holds a SharedRef to g, whose a holds the loan on y.
// How: H reaches itself through ?&Box[dyn.SharedRef], so t holds mh's whole loan and its deep twin and t.a reads what lies behind mh, bx's loan among it: keep holds it when bx is freed and when g ends. With a std view taken to reach nothing t.a was mh's field a, the loan on x.
import std.dyn

export struct H {
    export a: &i32
    export nx: ?&Box[dyn.SharedRef]
}

export Next(h: &H): &H {
    return match h.nx {
        some(b) { b.Ref().Get[H]() }
        none { h }
    }
}

Body(al: &Alloc) {
    x: i32 = 1
    var keep := &x
    if Cond() {
        y: i32 = 2
        g := H(a: &y, nx: none)
        bx := Box[dyn.SharedRef].New(al, dyn.SharedRef.Of(&g)).Must()
        mh := H(a: &x, nx: some(&bx))
        t := Next(&mh)
        keep = t.a // <- E0505
        bx.Free(al) // <- E0503
    }
    Use(keep)
}
