// Why: the witness is a package of its own, so pkg.mk says which of its
// modules may use unsafe code.
//
// What: the package `fieldbehind-opaque-view-phantom`, with one console bin.
//
// How: its one module, `.`, is listed in unsafe_modules, since Any's code reads a T at an address.

const Package = pkg.Package(
    name: "fieldbehind-opaque-view-phantom",
    bins: [pkg.Bin(name: "fieldbehind-opaque-view-phantom", root: ".", link_script: "", cpu: "", subsystem: "console")],
    deps: [],
    c_sources: [],
    c_imports: [],
    asm_sources: [],
    targets: [],
    unsafe_modules: ["."],
    links: [],
)
