// verdict: reject E0501
// rule: R13
// note: two exclusive borrows of one place in one construction still conflict
struct Two {
    a: mut i32
    b: mut i32
}

SameStruct() {
    var n: i32 = 1
    t := Two(a: mut n, b: mut n) // <- E0501
    *t.a = 2
}

SameRecord() {
    var n: i32 = 1
    t := (a: mut n, b: mut n) // <- E0501
    *t.a = 2
}
