// verdict: reject E0604
// case: R11.Mix
// also: H65
export struct Deep {
    export a: &i32
    export b: mut &i32
}

export Deep.Mix(mut self) {
    *self.b = self.a // <- E0604
}
