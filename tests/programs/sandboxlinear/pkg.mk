// Why: a WinJob or WinRestrictedToken owns a Windows handle that must be
// closed exactly once, which only a linear type with a consuming Close
// enforces at compile time.
//
// What: the sandboxlinear package: one binary that reports whether both
// handle types are linear. The app module reads std.raw, so it is in
// unsafe_modules.
//
// How: sandboxlinear.cases beside this directory runs it on both targets.
const Package = pkg.Package(
    name: "sandboxlinear",
    bins: [pkg.Bin(name: "sandboxlinear", root: "app", subsystem: "console")],
    deps: [pkg.Dep(name: "sandbox", kit: "sandbox")],
    unsafe_modules: ["app"],
    replace: [pkg.Dep(name: "kit:sandbox", path: "../../../kits/sandbox")],
)
