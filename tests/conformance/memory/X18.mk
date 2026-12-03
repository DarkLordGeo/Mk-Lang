// verdict: reject E0502 E0505
// rule: R8
// note: X18, a field read through a reference to a copy of a referent, or through a getter's result, when the type reaches itself: `Node` holds `?&Node`, so `rc.val` and `Head(&l).val` each read everything behind the place, the loan on `y` among it, though each is `n1.val`, the loan on `x`. Reading the field through the parameter itself (`n.val`) or through a borrow of the node (`h := &n1`, then `h.val`) is accepted
// Why: section 7 of doc/memory.md lists these sound programs among those Mk rejects.
// What: ValOfCopy returns rc.val of a copy of *n, and Copied keeps it past y (E0505); Written writes y while v, read as Head(&l).val, lives (E0502).
// How: a copy of what a parameter points at, and a getter's result that is a reference read out of its argument, may point below the place whose loan they hold, so with Node reaching itself the read takes in what lies behind n1 (R8).
struct Node {
    val: &i32
    next: ?&Node
}

struct LinkedList {
    head: &Node
    len: int
}

ValOfCopy(n: &Node): &i32 {
    c := *n
    rc := &c
    return rc.val
}

Head(l: &LinkedList): &Node {
    return l.head
}

Copied() {
    x: i32 = 1
    var keep := &x
    if Cond() {
        y: i32 = 2
        n2 := Node(val: &y, next: none)
        n1 := Node(val: &x, next: some(&n2))
        keep = ValOfCopy(&n1) // <- E0505
    }
    Use(keep)
}

Written() {
    x: i32 = 1
    var y: i32 = 2
    n2 := Node(val: &y, next: none)
    n1 := Node(val: &x, next: some(&n2))
    l := LinkedList(head: &n1, len: 2)
    v := Head(&l).val
    y = 3 // <- E0502
    Use(v)
}
