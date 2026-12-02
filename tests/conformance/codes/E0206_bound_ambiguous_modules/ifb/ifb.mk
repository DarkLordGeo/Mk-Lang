// Another interface declaring M, implemented for int.
export interface B {
    M(&self): int
}

impl B for int {
    M(&self): int {
        return 2
    }
}
