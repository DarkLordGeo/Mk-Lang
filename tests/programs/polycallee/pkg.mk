// Why: main.mk calls a cpu "avx2" function behind a run-time CPU test,
// which needs an unsafe block.
// What: the polycallee package: one bin, its one module unsafe.
// How: unsafe_modules lists the root module.
const Package = pkg.Package(
    name: "polycallee",
    bins: [pkg.Bin(name: "polycallee", root: ".", subsystem: "console")],
    unsafe_modules: ["."],
)
