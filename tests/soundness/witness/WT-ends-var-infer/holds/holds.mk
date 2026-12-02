// Why: the witness needs a value that holds a reference and a primitive that
// ends it.
//
// What: O, a holder of one reference, with Empty, Hold, Clear and Read.
//
// How: Clear is a primitive (`ends self`), so this module is listed in
// unsafe_modules (R18).

export view struct O {
    p: ?&i32
}

export Empty(): O {
    return O(p: none)
}

export O.Hold(mut self, x: &i32 into self) {
    self.p = some(x)
}

export O.Clear(mut self) ends self {
    self.p = none
}

export O.Read(&self): int {
    match self.p {
        some(r) {
            return int(*r)
        }
        none {
            return 0
        }
    }
}
