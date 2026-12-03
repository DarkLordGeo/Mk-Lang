// verdict: reject E0505
// Why: a sound program the call rule rejects: a function that picks one of its arguments is read as one that may point below either.
// What: Longer returns a or b itself, so Longer(&a1, &b1).val is a1.val or b1.val, the loan on x or on z; a1.next holds a2, whose val holds the loan on y, and y ends first.
// How: Node reaches itself, so the result holds a1's and b1's loans and their deep twins, and .val reads what lies behind a1, y's loan among it. Precision only: memory.md lists the rewrite (X18).
struct Node {
    val: &i32
    next: ?&Node
}

Count(n: &Node): int {
    var c := 1
    var cur := n
    for {
        match cur.next {
            some(t) {
                c += 1
                cur = t
            }
            none { break }
        }
    }
    return c
}

Longer(a: &Node, b: &Node): &Node {
    if Count(a) >= Count(b) {
        return a
    }
    return b
}

Body() {
    x: i32 = 1
    z: i32 = 3
    var keep := &x
    if Cond() {
        y: i32 = 2
        a2 := Node(val: &y, next: none)
        a1 := Node(val: &x, next: some(&a2))
        b1 := Node(val: &z, next: none)
        keep = Longer(&a1, &b1).val // <- E0505
    }
    Use(keep)
}