// Why: the const initializer calls a function in a lower module.
// What: the package containing the initializer and its helper.
// How: the two modules are checked without building an executable.

const Package = pkg.Package(
    name: "codes",
    bins: [],
    deps: [],
    c_sources: [],
    c_imports: [],
    asm_sources: [],
    targets: [],
    unsafe_modules: [],
    links: [],
)
