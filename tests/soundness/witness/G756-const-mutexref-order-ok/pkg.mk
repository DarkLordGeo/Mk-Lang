// Why: G756-const-mutexref-order-ok is a witness of two modules: the const lives in k, apart from the body that copies it.
// What: one console bin rooted at the package directory.
// How: k/k.mk holds the const, main.mk the body the borrow checker judges.
const Package = pkg.Package(
    name: "g756-const-mutexref-order-ok",
    bins: [pkg.Bin(name: "g756-const-mutexref-order-ok", root: ".", link_script: "", cpu: "", subsystem: "console")],
    deps: [],
    c_sources: [],
    c_imports: [],
    asm_sources: [],
    targets: [],
    unsafe_modules: [],
    links: [],
)
