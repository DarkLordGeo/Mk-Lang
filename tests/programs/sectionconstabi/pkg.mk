// A run test of a section const that names functions no body reads: the
// const in tab's module takes the address of lib.Rec[u16] (whose body
// lib.Rec[i16] shares) and of lib.F, so every pack must agree that both
// keep the C ABI. Under --backend=native tab's pack goes to LLVM (a section
// const) while lib's and app's, Count's become included, are native.
// sectionconstabi.cases holds the output every backend must print.
const Package = pkg.Package(
    name: "sectionconstabi",
    bins: [pkg.Bin(name: "sectionconstabi", root: "app", subsystem: "console")],
    unsafe_modules: ["tab"],
)
