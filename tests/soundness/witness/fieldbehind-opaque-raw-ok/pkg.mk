// Why: the witness is a package of its own, so pkg.mk says which of its
// modules may use unsafe code.
//
// What: the package `fieldbehind-opaque-raw-ok`, with one console bin.
//
// How: its one module, `.`, is listed in unsafe_modules, since it imports std.raw.

const Package = pkg.Package(
    name: "fieldbehind-opaque-raw-ok",
    bins: [pkg.Bin(name: "fieldbehind-opaque-raw-ok", root: ".", link_script: "", cpu: "", subsystem: "console")],
    deps: [],
    c_sources: [],
    c_imports: [],
    asm_sources: [],
    targets: [],
    unsafe_modules: ["."],
    links: [],
)
