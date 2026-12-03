// verdict: reject E0505
// Why: a generic type instance is loan-interior writable when a type argument is: Box[Cell[?&i32]] holds a Cell, so a store through a shared reference to the Box lands in it, and the Box must outlive what it stores.
// What: Run boxes a Cell[?&i32], a Holder keeps &bx, and Holder.Poke, whose clause is `x into self`, stores &short through self.r.Ref() into the cell; short dies at the end of the inner block while bx still holds its loan, and bx is read after that.
// How: Holder.Poke's store reaches bx only because Box[Cell[?&i32]] takes LoanInterior from its type argument (check/kinds.go); the call is then E0505, short being still borrowed by bx when its scope ends. Mutant M-D756-loan-interior keeps the flag off the instance, so the store stops at the shared reference, and the program is accepted: the cell keeps a reference to a dead local, which Run reads.
struct Holder {
    r: &Box[Cell[?&i32]]
}

Holder.Poke(mut self, x: &i32 into self) {
    self.r.Ref().Store(some(x))
}

Paint(depth: int, p: &i32): i32 {
    var x: [64]i32 = [*p; 64]
    if depth == 0 {
        return x[3]
    }
    return Paint(depth - 1, &x[1]) +% x[2]
}

Run(h: &Heap): OutOfMemory!i32 {
    bx := try Box[Cell[?&i32]].New(h.Alloc(), Cell[?&i32].New(none))
    if true {
        short: i32 = 5
        var k := Holder(r: &bx)
        k.Poke(&short) // <- E0505
    }
    var c: i32 = 1515870810
    _ = Paint(8, &c)
    var v: i32 = -1
    if r := bx.Ref().Load() {
        v = *r
    }
    bx.Free(h.Alloc())
    return v
}

export Main(sys: &System): WriteError!void {
    v := Run(sys.heap) else { -9 }
    try sys.Print("after {v}\n", (v))
}
