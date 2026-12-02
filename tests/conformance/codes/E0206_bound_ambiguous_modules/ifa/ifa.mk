// An interface declaring M, implemented for int.
export interface A {
    M(&self): int
}

impl A for int {
    M(&self): int {
        return 1
    }
}
