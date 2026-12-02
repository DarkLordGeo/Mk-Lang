// Why: a construction's and a record literal's &p and mut p fields are
// formed after its other fields, as a call's arguments are, in every build.
// What: each line prints the order a construction ran its fields' calls in
// (Note's log) beside the values the fields ended up with.
// How: Note appends a digit to a log; an index call inside a borrow field
// must run after the ordinary fields' calls.

struct Box {
    p: mut int
    q: int
}

struct GBox[T] {
    p: mut T
    q: int
}

struct Pair {
    a: Box
    b: int
}

struct Four {
    a: mut int
    b: int
    c: &int
    d: int
}

enum Ref {
    Some(p: mut int, q: int)
    Empty
}

Note(log: mut int, k: int): int {
    *log = *log * 10 + k
    return 0
}

Next(n: mut int): int {
    *n += 1
    return 0
}

StructOrder(): int {
    var log := 0
    var xs := [5, 6]
    b := Box(p: mut xs[Note(mut log, 1)], q: Note(mut log, 2))
    *b.p = 9
    return log * 100 + xs[0]
}

RecordOrder(): int {
    var log := 0
    var xs := [5, 6]
    b := (p: mut xs[Note(mut log, 1)], q: Note(mut log, 2))
    *b.p = 9
    return log * 100 + xs[0]
}

VariantOrder(): int {
    var log := 0
    var xs := [5, 6]
    r := Ref.Some(p: mut xs[Note(mut log, 1)], q: Note(mut log, 2))
    match r {
        .Some(p: p, q: _) {
            *p = 9
        }
        .Empty {
        }
    }
    return log * 100 + xs[0]
}

GenericOrder(): int {
    var log := 0
    var xs := [5, 6]
    b := GBox(p: mut xs[Note(mut log, 1)], q: Note(mut log, 2))
    *b.p = 9
    return log * 100 + xs[0]
}

InterleavedOrder(): int {
    var log := 0
    var xs := [5, 6]
    ys := [7, 8]
    b := Four(a: mut xs[Note(mut log, 1)], b: Note(mut log, 2), c: &ys[Note(mut log, 3)], d: Note(mut log, 4))
    *b.a = *b.c
    return log * 100 + xs[0]
}

NestedOrder(): int {
    var log := 0
    var xs := [5, 6]
    b := Pair(a: Box(p: mut xs[Note(mut log, 1)], q: Note(mut log, 2)), b: Note(mut log, 3))
    *b.a.p = 9
    return log * 100 + xs[0]
}

ReadFirst(): int {
    var n := 0
    var xs := [5, 6]
    b := Box(p: mut xs[Next(mut n)], q: n)
    *b.p = 9
    return n * 100 + b.q * 10 + xs[0]
}

Borrows(): int {
    var n := 1
    b := Box(p: mut n, q: n + 1)
    *b.p = b.q * 10
    return n
}

export Main(sys: &System): WriteError!void {
    try sys.Print("struct {a}\nrecord {b}\nvariant {c}\ngeneric {d}\n", (a: StructOrder(), b: RecordOrder(), c: VariantOrder(), d: GenericOrder()))
    try sys.Print("interleaved {a}\nnested {b}\nread {c}\nborrows {d}\n", (a: InterleavedOrder(), b: NestedOrder(), c: ReadFirst(), d: Borrows()))
}
