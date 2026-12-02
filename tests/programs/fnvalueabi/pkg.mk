// Why: a function's calling convention is chosen separately by every pack
// that defines or calls it, and under --backend=native some packs are
// emitted natively while others go through LLVM, so every pack must agree
// which functions are used as values.
// What: the fnvalueabi package: lib's functions (native-eligible) are used
// as values in glue (inline asm, so always LLVM-emitted) and called directly
// from app; glue's functions are used as values in lib and app.
// How: fnvalueabi.cases holds the one line every backend and profile prints.
const Package = pkg.Package(
    name: "fnvalueabi",
    bins: [pkg.Bin(name: "fnvalueabi", root: "app", subsystem: "console")],
    unsafe_modules: ["glue"],
)
