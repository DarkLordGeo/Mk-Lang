// verdict: reject E0505
// rule: R11
// note: private flow inference tracks stores into carriers across mutually recursive helpers and rejects a short-lived borrow at the end of its scope
struct Holder {
    p: ?&int
}

PutA(n: int, h: mut Holder, v: &int) {
    if n <= 0 {
        h.p = some(v)
        return
    }
    PutB(n - 1, h, v)
}

PutB(n: int, h: mut Holder, v: &int) {
    PutA(n, h, v)
}

export Caller(): int {
    outer := 1
    var h := Holder(p: some(&outer))
    if true {
        short := 99
        PutA(2, mut h, &short) // <- E0505
    }
    return match h.p {
        some(x) { *x }
        none { 0 }
    }
}
