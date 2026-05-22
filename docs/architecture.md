# git-remote-oci architecture

Git repositories are stored as **OCI Image Specification v1.1+** artifacts so enterprise registries accept manifests without custom registry forks. Registry I/O uses [go-containerregistry](https://github.com/google/go-containerregistry) (`remote.Get`, `remote.WriteLayer`, `remote.Put`, `remote.Layer`).

## Three layers

| Layer | OCI role | git-remote-oci responsibility |
| --- | --- | --- |
| **Config** | `manifest.config` blob | Ref database (`refs/*` → commit OIDs, `head` symref) |
| **Blobs** | `manifest.layers` | Raw `.pack` and `.idx` binaries |
| **Manifest** | Tag target (e.g. `main`) | Immutable snapshot; timeline of pack pairs |

## Media types

| Data | `mediaType` |
| --- | --- |
| Manifest wrapper | `application/vnd.oci.image.manifest.v1+json` |
| Artifact kind | `application/vnd.git.repository.v1+json` (`artifactType`) |
| Repository config | `application/vnd.git.repo.config.v1+json` |
| Packfile | `application/vnd.git.repo.packfile.v1+raw` |
| Index | `application/vnd.git.repo.idx.v1+raw` |

## Manifest timeline

- `layers` is ordered history: index `0` is the base pack pair; each push **appends** pack then idx at the end.
- Each pack layer annotates `git.index.digest` with the digest of its paired idx layer (idx may also appear as the next layer for sequential fetch).
- `config.digest` changes whenever any ref changes; the manifest is replaced atomically with `If-Match` on the previous manifest digest.

## Config blob (ref database)

```json
{
  "repoVersion": 1,
  "refs": {
    "refs/heads/main": "<commit>"
  },
  "head": "refs/heads/main"
}
```

One OCI tag → one manifest → one config snapshot. Updating `refs/heads/feature` requires a new config blob and manifest PUT.

## Push lifecycle (wire sequence)

```
Phase 1  GET  /v2/{repo}/manifests/{tag}
         GET  /v2/{repo}/blobs/{config-digest}     → remote tip for refs/heads/main

Phase 2  `git rev-list` exclusions → `pack-objects --revs --stdout` (incremental, not thin:
         prior objects may only exist in remote timeline layers)
         → pack-new.pack / pack-new.idx

Phase 3  POST /v2/{repo}/blobs/uploads/ (pack and idx in parallel when possible)
         HEAD existing digest → skip upload when blob already present
         PUT  upload → pack digest (streamed from disk, not buffered in memory)
         PUT  upload → idx digest

Phase 4  upload new config blob
         append pack + idx to manifest.layers
         PUT  /v2/{repo}/manifests/{tag}
              If-Match: sha256:{prior-manifest-digest}
```

## Squash

The helper advertises a `squash` capability. It collapses every pack/index pair in the manifest timeline into one repacked pair (refs in the config blob are unchanged). Old blob layers remain in the registry until garbage-collected by the registry.

```bash
git-remote-oci squash origin
# or: printf 'capabilities\n\nsquash\n\n' | git-remote-oci origin "$(git config remote.origin.url)"
```

## Fetch optimization

| Mode | Behavior |
| --- | --- |
| Full clone | Walk timeline oldest → newest; download each pack/idx pair |
| Shallow (`--depth N`) | Select last *N* pairs only (`internal/fetch.selectPairs`) |
| Diagnostics | `IndicesOnly`: download idx layers first via manifest pairing |

Future work: HTTP Range on pack blobs using idx offset tables.

## Code map

```
cmd/git-remote-oci/          git-remote-helper entry
internal/oci/                Manifest, RepoConfig, media types
internal/registry/           go-containerregistry client (GCRClient)
internal/push/               Four-phase push orchestration
internal/fetch/              Timeline-aware fetch and depth selection
internal/remote/             Helper protocol (capabilities, list, push, fetch)
```

## Registry compatibility

- Uses standard manifest `schemaVersion: 2` and `application/vnd.oci.image.manifest.v1+json`.
- Declares `artifactType` per OCI v1.1 artifact guidance so non-container content is explicit.
- Custom `vnd.git.*` types isolate blobs from image layers while remaining valid descriptors.
