// verdict: reject E0505
// Why: a sound program the level rule rejects: a getter that hands back a stored reference is read as one that may point below it.
// What: Head returns l.head, n1 itself, so Head(&l).val is n1.val, the loan on x; n1.next holds n2, whose val holds the loan on y, and y ends first.
// How: l.head is a reference read out of l, not a borrow of n1, and n1's type reaches itself: the result holds n1's loan and its deep twin, so .val reads what lies behind n1, y's loan among it. Precision only: memory.md lists the rewrite (X18).
struct Node {
    val: &i32
    next: ?&Node
}

struct LinkedList {
    head: &Node
    len: int
}

Head(l: &LinkedList): &Node {
    return l.head
}

Body() {
    x: i32 = 1
    var keep := &x
    if Cond() {
        y: i32 = 2
        n2 := Node(val: &y, next: none)
        n1 := Node(val: &x, next: some(&n2))
        l := LinkedList(head: &n1, len: 2)
        keep = Head(&l).val // <- E0505
    }
    Use(keep)
}