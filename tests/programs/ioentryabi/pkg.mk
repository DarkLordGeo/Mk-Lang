// Why: a function stored in an IoTable entry that no body reads is used
// as a value only by the table's data, while a direct call may still bring
// it into the build, so collection leaves it unmarked and every pack must
// still agree it keeps the C ABI.
// What: the ioentryabi package: ops holds a const IoTable whose prockill
// entry is lib.Kill; app calls lib.Kill directly and takes the table's
// address without reading an entry.
// How: ioentryabi.cases holds the one line every backend and profile prints.
const Package = pkg.Package(
    name: "ioentryabi",
    bins: [pkg.Bin(name: "ioentryabi", root: "app", subsystem: "console")],
)
