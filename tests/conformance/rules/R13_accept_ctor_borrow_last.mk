// verdict: ok
// rule: R13
// note: a constructor's or record literal's &p and mut p fields are formed after its other fields, as a call's arguments are
struct Box {
    p: mut i32
    q: i32
}

struct GBox[T] {
    p: mut T
    q: int
}

struct Lst {
    r: mut [3]int
    n: int
}

enum Ref {
    Some(p: mut i32, q: i32)
    Empty
}

Get(p: &i32): i32 {
    return *p
}

Struct() {
    var n: i32 = 1
    b := Box(p: mut n, q: Get(&n))
    *b.p = 5
}

StructRead() {
    var n: i32 = 1
    b := Box(p: mut n, q: n)
    *b.p = b.q
}

Len() {
    var xs := [1, 2, 3]
    b := Lst(r: mut xs, n: xs.Len())
    b.r[0] = b.n
}

Record() {
    var n: i32 = 1
    b := (p: mut n, q: Get(&n))
    *b.p = b.q
}

RecordRead() {
    var n: i32 = 1
    b := (p: mut n, q: n)
    *b.p = b.q
}

Variant() {
    var n: i32 = 1
    r := Ref.Some(p: mut n, q: Get(&n))
    match r {
        .Some(p: p, q: q) {
            *p = q
        }
        .Empty {
        }
    }
}

Generic() {
    var xs := [1, 2, 3]
    b := GBox(p: mut xs, q: xs.Len())
    b.p[0] = b.q
}
