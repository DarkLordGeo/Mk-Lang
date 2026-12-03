// verdict: reject E0505
// Why: a sound program the opaque rule rejects: a std view with no type argument is opaque to the self-reach walk, though Path holds only its bytes.
// What: Newer returns a or b itself, so Newer(&f1, &f2).name is &n1 or &n2; tag holds the loan on t, which ends first.
// How: File holds a Path, which the walk cannot tell from dyn.SharedRef (a view with no type argument that keeps any T's address), so File counts as reaching itself: .name reads what lies behind f1 and f2, t's loan among it. Precision only: memory.md lists the rewrite (X18).
struct File {
    name: &i32
    tag: &i32
    path: Path
}

Newer(a: &File, b: &File): &File {
    if *a.name > *b.name {
        return a
    }
    return b
}

Body(p1: Path, p2: Path) {
    n1: i32 = 1
    n2: i32 = 2
    var keep := &n1
    if Cond() {
        t: i32 = 3
        f1 := File(name: &n1, tag: &t, path: p1)
        f2 := File(name: &n2, tag: &t, path: p2)
        keep = Newer(&f1, &f2).name // <- E0505
    }
    Use(keep)
}