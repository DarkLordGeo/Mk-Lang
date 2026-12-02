// Why: a run test of guards that write the value a match reads through a
// reference: the arms after a failed guard test the value as the guard left it.
// What: the package of the matchguardref program, one console bin.
// How: main.mk prints each form; live/ holds the cross-module forms.
const Package = pkg.Package(
    name: "matchguardref",
    bins: [pkg.Bin(name: "matchguardref", root: ".", subsystem: "console")],
)
