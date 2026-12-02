// Why: a run test of the getters of an opaque C union, whose bytes safe
// code writes.
// What: the package opaquebits: main.mk over the C import o (o.h, o.c).
// How: main.mk calls C in unsafe blocks, so its module is unsafe.
const Package = pkg.Package(
    name: "opaquebits",
    bins: [pkg.Bin(name: "opaquebits", root: ".", subsystem: "console")],
    c_sources: [pkg.CSource(path: "o.c")],
    c_imports: [pkg.CImport(name: "o", headers: ["o.h"])],
    unsafe_modules: ["."],
)
