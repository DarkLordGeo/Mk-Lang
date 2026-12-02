// A file of the same module that binds lim to the callee's lim, so its
// restated clause meets the callee's.
import lib
import lim

Right[const J: int](): int
    requires J >= 0 && J < lim.Lim
{
    return lib.At[J]()
}
