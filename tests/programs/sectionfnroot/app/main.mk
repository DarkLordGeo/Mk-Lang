// Why: the program must reach tab's section items without reaching lib.
// What: Main prints a seed from tab.Seed.
// How: nothing here calls lib; tab is reached only through Seed.
import tab

export Main(sys: &System): WriteError!void {
    n := tab.Seed() + sys.args.Len()
    try sys.Print("seed {n}\n", (n,))
}
