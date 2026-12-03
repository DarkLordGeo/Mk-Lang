// Why: the native backend lowers `become` itself; its tail calls must agree
// with LLVM's in every way a program can observe.
// What: the nativebecome package: chains (tail calls, emitted natively),
// probe and keep (inline asm, so LLVM-emitted under --backend=native too)
// and app (Main).
// How: TestNativeBackendBecome builds it for x86_64-windows (keep's asm is
// Win64's) with each backend and compares the runs.
const Package = pkg.Package(
    name: "nativebecome",
    bins: [pkg.Bin(name: "nativebecome", root: "app", subsystem: "console")],
    unsafe_modules: ["probe", "keep"],
)
