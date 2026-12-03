// Why: the witness is a package of its own, so pkg.mk says which of its
// modules may use unsafe code.
//
// What: the package `fieldbehind-opaque-view-u8ref`, with one console bin.
//
// How: its one module, `.`, is listed in unsafe_modules, since Link's code casts a T's address.

const Package = pkg.Package(
    name: "fieldbehind-opaque-view-u8ref",
    bins: [pkg.Bin(name: "fieldbehind-opaque-view-u8ref", root: ".", link_script: "", cpu: "", subsystem: "console")],
    deps: [],
    c_sources: [],
    c_imports: [],
    asm_sources: [],
    targets: [],
    unsafe_modules: ["."],
    links: [],
)
