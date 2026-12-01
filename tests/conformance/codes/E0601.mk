// verdict: reject E0601
PrivPick(a: &i32, b: &i32, first: bool): &i32 {
    if first {
        return a
    }
    return b
}

export Pick(a: &i32, b: &i32, first: bool): &i32 { // <- E0601
    if first {
        return a
    }
    return b
}
