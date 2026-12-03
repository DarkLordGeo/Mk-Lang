// verdict: reject E0505
// Why: a sound program the level rule rejects: an exported method's `from self.head` result is read as one that may point below the node self.head points at.
// What: l.Head() returns self.head, n1 itself, so l.Head().val is n1.val, the loan on x; n1.next holds n2, whose val holds the loan on y, and y ends first.
// How: the result holds what self.head holds, n1's loan, and Node reaches itself, so .val reads what lies behind n1, y's loan among it. Precision only: memory.md lists the rewrite (X18).
export struct Node {
    export val: &i32
    export next: ?&Node
}

export struct LinkedList {
    export head: &Node
    export len: int
}

export LinkedList.Head(&self): &Node from self.head {
    return self.head
}

Body() {
    x: i32 = 1
    var keep := &x
    if Cond() {
        y: i32 = 2
        n2 := Node(val: &y, next: none)
        n1 := Node(val: &x, next: some(&n2))
        l := LinkedList(head: &n1, len: 2)
        keep = l.Head().val // <- E0505
    }
    Use(keep)
}