// Why: a const whose type can take stores but whose value reaches nothing that can.
// What: L holds a slice and an optional reference to a Mutex[?&i32]; D is L with both empty.
// How: m's type, a reference to a Mutex holding a reference, takes stores; D's value sets it to none.
export struct L {
    export d: []u8
    export m: ?&Mutex[?&i32]
}

export const D: L = L(d: [], m: none)
