// Entry point orchestrating the crucible_browser server, confined worker, shared memory, and compositor.

import std.http
import src.compositor
import src.model
import src.server
import src.shm
import src.worker

RunCompTask(h: &Heap, io: Io, tile_shm: &shm.TileShm, ch: &Chan[Box[worker.TileDesc]], out_hash: mut u64) {
    *out_hash = compositor.RunCompositor(h, io, tile_shm, ch, 6)
}

export Main(sys: &System) {
    app := server.MakeServerApp(sys.arena).Must()
    var srv := http.Server.Listen(sys, "127.0.0.1:0").Must()
    port := srv.Port()

    var tile_shm := shm.TileShm.New(6).Must()
    defer tile_shm.Release()

    var ch := Chan[Box[worker.TileDesc]].New(sys.heap.Alloc(), 8).Must()
    defer ch.FreeEmpty(sys.heap.Alloc())
    var manifest_hash: u64 = 0
    var sandbox_hash: u64 = 0
    var compositor_hash: u64 = 0

    scope srv_scope := sys.io.Scope() {
        srv_scope.go server.RunServer(&srv, &app)
        scope work_scope := sys.io.Scope() {
            work_scope.go RunCompTask(sys.heap, sys.io, &tile_shm, &ch, mut compositor_hash)
            worker.RunWorkers(sys, port, &tile_shm, &ch, mut manifest_hash, mut sandbox_hash)
        }
        srv_scope.Cancel()
    }
    srv.Close()

    g := app.stats.Lock(sys.io).Must()
    st := *g.Ref()
    g.Unlock()

    if st.h2_requests < 8 || st.streamed_chunks == 0 {
        Panic("crucible_browser: expected H2C requests and streamed Response.Flush chunks")
    }
    if tile_shm.Size() <= 0 || sandbox_hash == 0 || manifest_hash == 0 || compositor_hash == 0 {
        Panic("crucible_browser: pipeline produced zero state")
    }

    var final_cs: u64 = manifest_hash
    final_cs = model.FnvMix64(final_cs, sandbox_hash)
    final_cs = model.FnvMix64(final_cs, compositor_hash)
    final_cs = model.FnvMix64(final_cs, u64(st.h2_requests))
    final_cs = model.FnvMix64(final_cs, u64(st.streamed_chunks))
    final_cs = model.FnvMix64(final_cs, Cast[u64](tile_shm.Size()))

    sys.Print("CHECKSUM={cs:016x}\n", (cs: final_cs)).Must()
}
