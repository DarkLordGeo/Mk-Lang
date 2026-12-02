// Run uses Second, declared in another file of m, as an array element.
export Run(c: bool): i32 {
    x: i32 = 1
    var keep: &i32 = &x
    fs := [Second] // <- E0608
    if c {
        y: i32 = 2
        keep = fs[0](&x, &y)
    }
    return *keep
}
