// Browser scene manifest JSON models with field-rename, optional, and skip codec directives.

import std.json

export struct AssetEntry {
    /// json: "asset-id"
    export id: int
    /// json: "path"
    export path: str
    /// json: "kind"
    export kind: str
    /// json: "cache-control", optional
    export cache_control: ?str
    /// json: skip
    export local_tag: u64
}

export struct SceneManifest {
    /// json: "scene-id"
    export scene_id: int
    /// json: "cache-control", optional
    export cache_control: ?str
    export entries: []AssetEntry
}

gen json.Codec(AssetEntry)
gen json.Codec(SceneManifest)

export FnvMix64(h: u64, v: u64): u64 {
    return ((h ^ v) *% 1099511628211) ^ (v >> 13)
}

export FnvBytes(h: u64, bs: []u8): u64 {
    var acc := h
    for b in bs {
        acc = (acc ^ u64(b)) *% 1099511628211
    }
    return acc
}
