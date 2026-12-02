// Why: testdata/asm/clobberout is a package of its own, built and run by
// TestClobberABIClassOutputsNative.
// What: its manifest: one console binary, the root module unsafe.
// How: mk build and mk run read it from the copied directory.
const Package = pkg.Package(
    name: "clobberout",
    bins: [pkg.Bin(name: "clobberout", root: ".", subsystem: "console")],
    unsafe_modules: ["."],
)
