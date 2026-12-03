// verdict: reject E0505
// Why: a sound program the level rule rejects: a tree's root getter is read as one that may hand back a node below the root.
// What: Root returns f.root, top itself, so Root(&f).key is top.key, the loan on k; top.left holds leaf, whose key holds the loan on lk, and lk ends first.
// How: f.root is a reference read out of f, and Tree reaches itself, so the result holds top's loan and its deep twin, and .key reads what lies behind top, lk's loan among it. Precision only: memory.md lists the rewrite (X18).
struct Tree {
    key: &i32
    left: ?&Tree
    right: ?&Tree
}

struct Forest {
    root: &Tree
    size: int
}

Root(f: &Forest): &Tree {
    return f.root
}

Body() {
    k: i32 = 1
    var keep := &k
    if Cond() {
        lk: i32 = 2
        leaf := Tree(key: &lk, left: none, right: none)
        top := Tree(key: &k, left: some(&leaf), right: none)
        f := Forest(root: &top, size: 2)
        keep = Root(&f).key // <- E0505
    }
    Use(keep)
}