// Reaches tab only through Seed; nothing calls lib.
import tab

export Main(sys: &System): WriteError!void {
    n := tab.Seed() + sys.args.Len()
    try sys.Print("seed {n}\n", (n,))
}
