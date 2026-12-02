// A run test of a section const that names functions no body reads: the
// const in tab's module takes the address of lib.Rec[u16] (whose body
// lib.Rec[i16] shares) and of lib.F, so every pack must agree that both
// keep the C ABI. app's pack has a tail call, so the LLVM backend emits
// it under --backend=native too, while lib's pack may be emitted natively.
// sectionconstabi.cases holds the output every backend must print.
const Package = pkg.Package(
    name: "sectionconstabi",
    bins: [pkg.Bin(name: "sectionconstabi", root: "app", subsystem: "console")],
    unsafe_modules: ["tab"],
)
