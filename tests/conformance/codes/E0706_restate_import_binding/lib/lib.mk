// A callee whose clause names lim's Lim through its import.
import lim

export At[const N: int](): int
    requires N >= 0 && N < lim.Lim
{
    return N
}
