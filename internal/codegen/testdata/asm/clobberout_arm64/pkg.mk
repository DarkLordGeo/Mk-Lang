// Why: testdata/asm/clobberout_arm64 is a package of its own, built by
// TestClobberABIClassOutputsNative.
// What: its manifest: one console binary, the root module unsafe.
// How: mk build and mk run read it from the copied directory.
const Package = pkg.Package(
    name: "clobberout_arm64",
    bins: [pkg.Bin(name: "clobberout_arm64", root: ".", subsystem: "console")],
    unsafe_modules: ["."],
)
