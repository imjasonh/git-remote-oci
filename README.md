# git-remote-oci

Store Git repositories in OCI-compatible registries using custom artifact media types, a config ref-database, and an append-only packfile timeline in the manifest.

## Design

See [docs/architecture.md](docs/architecture.md) for media types, manifest layout, push/fetch sequences, and module boundaries.

## Build

```bash
go test ./...   # integration tests: incremental push timeline, shallow fetch/clone, git push via helper, squash → git clone
go build -o git-remote-oci ./cmd/git-remote-oci
```

Install on `PATH` as `git-remote-oci` so Git invokes it for `oci::` remotes:

```bash
git remote add origin oci::registry.example.com/my-app
git push origin main
```

## Status

Working git-remote-helper using go-containerregistry (`authn.DefaultKeychain`):

- `list` / `list for-push` — refs from the OCI config blob (manifest tag `git`, override with `GIT_REMOTE_OCI_TAG`)
- `push` — incremental `pack-objects` (`^remote-tip`, non-thin) → upload pack/idx → update config/manifest (`If-Match`)
- `fetch` — download manifest timeline → install packs under `$GIT_DIR/objects/pack`
- `option depth N` — shallow fetch (last *N* pack pairs)
- `squash` — collapse all timeline packs into one repacked layer (CLI: `git-remote-oci squash <remote>`)

Requires `git` on `PATH`. Remote URL form: `oci::registry.example.com/org/repo`.

```bash
go build -o git-remote-oci ./cmd/git-remote-oci
cp git-remote-oci "$(git --exec-path)/"
docker login registry.example.com   # or gcloud auth configure-docker, etc.
git remote add origin oci::registry.example.com/my-app
git push -u origin main
git fetch origin
```

Over time, your OCI registry will fill with packfiles. To compact them, run `git-remote-oci squash`:

```bash
git-remote-oci squash origin              # git remote name
git-remote-oci squash ttl.sh/git:git      # registry path + manifest tag
git-remote-oci squash oci::ttl.sh/git     # full oci:: URL
```

Progress output (spinner, gradient bars, styled phases) goes to **stderr** when Git enables the `progress` option or when `GIT_REMOTE_OCI_PROGRESS=1`. Set `GIT_REMOTE_OCI_PLAIN=1` to disable ANSI styling. Set `GIT_REMOTE_OCI_TIMING=1` to log per-phase durations on stderr.

Push uploads pack and index blobs in parallel from disk (streaming `io.Reader` layers, no full-pack buffering in the registry client). Blobs whose digest already exists in the repository are skipped before upload.

## License

TBD
