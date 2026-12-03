// verdict: reject E0505
// Why: a sound program the opaque rule rejects: a std view with no type argument is opaque to the self-reach walk, though Words holds only a str and an int.
// What: Best returns a or b itself, so Best(&e1, &e2).key is &k1 or &k2; note holds the loan on n, which ends first.
// How: Entry holds a Words, which the walk cannot tell from dyn.SharedRef (a view with no type argument that keeps any T's address), so Entry counts as reaching itself: .key reads what lies behind e1 and e2, n's loan among it. Precision only: memory.md lists the rewrite (X18).
struct Entry {
    key: &i32
    note: &i32
    words: Words
}

Best(a: &Entry, b: &Entry): &Entry {
    if *a.key >= *b.key {
        return a
    }
    return b
}

Body() {
    k1: i32 = 1
    k2: i32 = 2
    var keep := &k1
    if Cond() {
        n: i32 = 3
        e1 := Entry(key: &k1, note: &n, words: "a b".Words())
        e2 := Entry(key: &k2, note: &n, words: "c d".Words())
        keep = Best(&e1, &e2).key // <- E0505
    }
    Use(keep)
}