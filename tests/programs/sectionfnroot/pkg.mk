// Why: a section keeps the data that names a function linked, so each
// function only section consts and a section var name must be emitted
// though no body calls or reads it.
// What: the sectionfnroot package: lib holds those functions and nothing a
// body reaches; tab holds the section items.
// How: sectionfnroot.cases holds the output.
const Package = pkg.Package(
    name: "sectionfnroot",
    bins: [pkg.Bin(name: "sectionfnroot", root: "app", subsystem: "console")],
    unsafe_modules: ["tab"],
)
