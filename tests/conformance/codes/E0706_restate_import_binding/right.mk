// A clause that names the callee module's own item is restated through
// this file's import of that module.
import lib

Right[const J: int](): int
    requires J >= 0 && J < lib.Cap
{
    return lib.Below[J]()
}
