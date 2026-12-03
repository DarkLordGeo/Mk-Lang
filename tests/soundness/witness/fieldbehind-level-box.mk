// verdict: reject E0503 E0505
// Why: a value read through a Box below a reference parameter's referent is not a field of the referent.
// What: ReadDeep's bx is the reference h.nx holds, to a Box whose H holds the loan on y; t := bx.Ref() points at that H, so t.a is the loan on y.
// How: bx, and the result of bx.Ref(), hold q's inner loan, below the referent, so the inner loan t.a reads stays untagged and the result is B(1, *): it holds the loan on bx too, so bx.Free is refused under keep. Tagged with t.a's path it was B(1, [0]), mh's field a, the loan on x, and keep reads y's dead slot.
struct H {
    a: &i32
    nx: ?&Box[H]
}

ReadDeep(q: &?H, d: &i32): &i32 {
    return match q {
        some(h) {
            n := &h.nx
            v := *n
            match v {
                some(bx) {
                    t := bx.Ref()
                    t.a
                }
                none { d }
            }
        }
        none { d }
    }
}

Body(al: &Alloc): OutOfMemory!void {
    x: i32 = 1
    var keep := &x
    if Cond() {
        y: i32 = 2
        bx := try Box[H].New(al, H(a: &y, nx: none))
        mh: ?H = some(H(a: &x, nx: some(&bx)))
        keep = ReadDeep(&mh, &x) // <- E0505
        bx.Free(al) // <- E0503
    }
    Use(keep)
}
