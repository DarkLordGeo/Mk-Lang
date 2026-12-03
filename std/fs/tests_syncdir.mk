// Why: fs.SyncDir is the one call that makes a create, rename or remove
// durable, so it must succeed on a directory on every target and refuse a
// file and a missing path as the other path calls do.
// What: test blocks for SyncDir, run by mk test --std=std.fs.
// How: each block works on paths named mk_tsd_<id> in the working
// directory, removes them before and after, and ends with no leak.

test "SyncDir syncs a directory after a create, a rename and a remove, and refuses a file and a missing path" (sys: &System) {
    d := "mk_tsd_dir"
    f := "mk_tsd_dir/a"
    g := "mk_tsd_dir/b"
    TfsGone(sys.io, g)
    TfsGone(sys.io, f)
    TfsGone(sys.io, d)
    MakeDir(sys.io, d).Must()
    SyncDir(sys.io, d).Must()
    WriteAll(sys.io, f, "x".AsBytes()).Must()
    SyncDir(sys.io, d).Must()
    Rename(sys.io, f, g).Must()
    SyncDir(sys.io, d).Must()
    SyncDir(sys.io, ".").Must()
    var file_err := ""
    SyncDir(sys.io, g) else e {
        file_err = TfsName(sys.arena, e)
    }
    Remove(sys.io, g).Must()
    SyncDir(sys.io, d).Must()
    Remove(sys.io, d).Must()
    var gone_err := ""
    SyncDir(sys.io, d) else e {
        gone_err = TfsName(sys.arena, e)
    }
    Assert(file_err == "NotDirectory")
    Assert(gone_err == "NotFound")
}
