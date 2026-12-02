// A run test of functions that only section consts and a section var name:
// no body calls or reads them, yet each is emitted, since the section keeps
// the data that names it linked. lib holds those functions and nothing a
// body reaches; tab holds the section items. sectionfnroot.cases holds the
// output.
const Package = pkg.Package(
    name: "sectionfnroot",
    bins: [pkg.Bin(name: "sectionfnroot", root: "app", subsystem: "console")],
    unsafe_modules: ["tab"],
)
