// verdict: reject E0604
export struct Slot {
    export r: mut &i32
}

PrivSet(s: mut Slot, v: &i32) {
    *s.r = v
}

export Set(s: mut Slot, v: &i32) {
    *s.r = v // <- E0604
}
