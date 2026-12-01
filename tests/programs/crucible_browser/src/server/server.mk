// HTTP/2 (h2c) server streaming Brotli-compressed JSON manifests and embedded image assets with O(1) Flush memory.

import std.http
import std.time
import src.assets
import src.model

export struct ServerStats {
    export h2_requests: u32
    export streamed_chunks: u32
}

export view struct ServerApp {
    export manifest_json: str
    export manifest_br: []u8
    export jpeg_bytes: []u8
    export gif_bytes: []u8
    export webp_bytes: []u8
    export stats: Mutex[ServerStats]
}

BuildManifestJson(a: &Arena): OutOfMemory!str from a {
    var entries: [3]model.AssetEntry = [
        model.AssetEntry(id: 101, path: "/img/tile.jpg", kind: "jpeg", cache_control: some("public, max-age=120"), local_tag: 7),
        model.AssetEntry(id: 102, path: "/img/anim.gif", kind: "gif", cache_control: none, local_tag: 8),
        model.AssetEntry(id: 103, path: "/img/sprite.webp", kind: "webp", cache_control: some("immutable"), local_tag: 9),
    ]
    manifest := model.SceneManifest(
        scene_id: 42,
        cache_control: some("max-age=60, must-revalidate"),
        entries: entries[..],
    )
    var t := Text.New(a)
    var w := t.Writer()
    manifest.FormatJson(mut w) else {
        fail OutOfMemory
    }
    return try a.Dup(t.Str())
}

export MakeServerApp(a: &Arena): OutOfMemory!ServerApp from a {
    mjson := try BuildManifestJson(a)
    mbr := try assets.BuildBrotliUncompressed(a, mjson.AsBytes())
    webp := try assets.BuildSampleWebp(a)
    jpeg := try a.Slice[u8](assets.SampleJpeg.Len())
    for i in 0..assets.SampleJpeg.Len() {
        jpeg[i] = assets.SampleJpeg[i]
    }
    gif := try a.Slice[u8](assets.SampleGif.Len())
    for i in 0..assets.SampleGif.Len() {
        gif[i] = assets.SampleGif[i]
    }
    return ServerApp(
        manifest_json: mjson,
        manifest_br: mbr,
        jpeg_bytes: jpeg[..],
        gif_bytes: gif[..],
        webp_bytes: webp,
        stats: Mutex[ServerStats].New(ServerStats(h2_requests: 0, streamed_chunks: 0)),
    )
}

StreamAsset(app: &ServerApp, a: &Arena, io: Io, res: mut http.Response, link: &http.Link, ctype: str, data: []u8): http.Error!void {
    _ = a
    res.Status(200)
    try res.Header("Content-Type", ctype)
    try res.Header("Cache-Control", "max-age=60")
    var pos := 0
    for pos < data.Len() {
        var take := data.Len() - pos
        if take > 24 {
            take = 24
        }
        try res.Body(data[pos..pos + take])
        try res.Flush(io, link)
        var g := app.stats.Lock(io) else {
            pos += take
            continue
        }
        g.Mut().streamed_chunks += 1
        g.Unlock()
        pos += take
    }
}

CountH2(app: &ServerApp, io: Io) {
    var g := app.stats.Lock(io) else {
        return
    }
    g.Mut().h2_requests += 1
    g.Unlock()
}

HandleReq(app: &ServerApp, a: &Arena, io: Io, req: &http.Request, res: mut http.Response, link: &http.Link): http.Error!void {
    match link.Version() {
        .Http2 { CountH2(app, io) }
        _ {}
    }
    if req.path == "/manifest.br" {
        res.Status(200)
        try res.Header("Content-Type", "application/json")
        try res.Header("Content-Encoding", "br")
        try res.Header("Cache-Control", "max-age=60")
        try res.Body(app.manifest_br)
        return
    }
    if req.path == "/manifest-raw.br" {
        res.Status(200)
        try res.Header("Content-Type", "application/octet-stream")
        try res.Body(app.manifest_br)
        return
    }
    if req.path == "/img/tile.jpg" {
        try StreamAsset(app, a, io, res, link, "image/jpeg", app.jpeg_bytes)
        return
    }
    if req.path == "/img/anim.gif" {
        try StreamAsset(app, a, io, res, link, "image/gif", app.gif_bytes)
        return
    }
    if req.path == "/img/sprite.webp" {
        try StreamAsset(app, a, io, res, link, "image/webp", app.webp_bytes)
        return
    }
    res.Status(404)
    try res.Body("not found".AsBytes())
}

export RunServer(srv: &http.Server, app: &ServerApp) {
    var opts := http.DefaultServerOptions
    opts.h2c = true
    opts.keep_alive = time.Seconds(5)
    srv.Serve(&opts, app, HandleReq) else {}
}
