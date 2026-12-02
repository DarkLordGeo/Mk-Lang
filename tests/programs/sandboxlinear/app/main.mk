// Why: a handle owner the compiler lets a program copy, drop or close twice
// closes whatever handle later reuses the slot, or leaks its own.
//
// What: prints, for WinJob and WinRestrictedToken, whether the type is
// linear, and exits 1 when one is not. Expected output: sandboxlinear.out.
//
// How: raw.IsLinear, a constant per type, on every target.
import sandbox
import std.raw

export Main(sys: &System): WriteError|OutOfMemory!int {
    var out := sys.Stdout()
    job := raw.IsLinear[sandbox.WinJob]()
    token := raw.IsLinear[sandbox.WinRestrictedToken]()
    try Print(mut out, "WinJob linear: {j}\n", (j: job))
    try Print(mut out, "WinRestrictedToken linear: {t}\n", (t: token))
    try out.Flush()
    return if job && token { 0 } else { 1 }
}
