package oci_test

import (
	"encoding/json"
	"testing"

	"github.com/git-remote-oci/git-remote-oci/internal/oci"
	"github.com/opencontainers/go-digest"
)

// Valid 64-character sha256 hex digests for tests.
const (
	digestPack1 = "sha256:4a88f72a4a88f72a4a88f72a4a88f72a4a88f72a4a88f72a4a88f72a4a88f72a"
	digestIdx1  = "sha256:8b33a11f8b33a11f8b33a11f8b33a11f8b33a11f8b33a11f8b33a11f8b33a11f"
	digestPack2 = "sha256:fe991a0cfe991a0cfe991a0cfe991a0cfe991a0cfe991a0cfe991a0cfe991a0c"
	digestIdx2  = "sha256:11bb2c3d11bb2c3d11bb2c3d11bb2c3d11bb2c3d11bb2c3d11bb2c3d11bb2c3d"
	digestCfg   = "sha256:d572221bd572221bd572221bd572221bd572221bd572221bd572221bd572221b"
	digestPackA = "sha256:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	digestIdxB  = "sha256:bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
)

func TestManifestTimelineFromSpecExample(t *testing.T) {
	for _, d := range []string{digestPack1, digestIdx1, digestPack2, digestIdx2, digestCfg} {
		if _, err := digest.Parse(d); err != nil {
			t.Fatalf("invalid test digest %q: %v", d, err)
		}
	}

	raw := []byte(`{
  "schemaVersion": 2,
  "mediaType": "application/vnd.oci.image.manifest.v1+json",
  "artifactType": "application/vnd.git.repository.v1+json",
  "config": {
    "mediaType": "application/vnd.git.repo.config.v1+json",
    "digest": "` + digestCfg + `",
    "size": 1024
  },
  "layers": [
    {
      "mediaType": "application/vnd.git.repo.packfile.v1+raw",
      "digest": "` + digestPack1 + `",
      "size": 4194304,
      "annotations": { "git.index.digest": "` + digestIdx1 + `" }
    },
    {
      "mediaType": "application/vnd.git.repo.idx.v1+raw",
      "digest": "` + digestIdx1 + `",
      "size": 245760
    },
    {
      "mediaType": "application/vnd.git.repo.packfile.v1+raw",
      "digest": "` + digestPack2 + `",
      "size": 1048576,
      "annotations": { "git.index.digest": "` + digestIdx2 + `" }
    },
    {
      "mediaType": "application/vnd.git.repo.idx.v1+raw",
      "digest": "` + digestIdx2 + `",
      "size": 65536
    }
  ]
}`)
	man, err := oci.ParseManifest(raw)
	if err != nil {
		t.Fatal(err)
	}
	pairs, err := man.Timeline()
	if err != nil {
		t.Fatal(err)
	}
	if len(pairs) != 2 {
		t.Fatalf("got %d pairs, want 2", len(pairs))
	}
	if pairs[1].Pack.Digest != digest.Digest(digestPack2) {
		t.Fatalf("newest pack: %s", pairs[1].Pack.Digest)
	}
	tail, ok, err := man.TailPair()
	if err != nil || !ok {
		t.Fatal(err, ok)
	}
	if tail.Idx.Digest != digest.Digest(digestIdx2) {
		t.Fatalf("tail idx: %s", tail.Idx.Digest)
	}
}

func TestSetTimeline(t *testing.T) {
	man := oci.NewManifest()
	pack := oci.Descriptor{MediaType: oci.MediaTypePackfile, Digest: digest.Digest(digestPackA), Size: 1}
	idx := oci.Descriptor{MediaType: oci.MediaTypeIndex, Digest: digest.Digest(digestIdxB), Size: 2}
	if err := man.AppendPackPair(pack, idx); err != nil {
		t.Fatal(err)
	}
	pack2 := oci.Descriptor{MediaType: oci.MediaTypePackfile, Digest: digest.Digest(digestPack2), Size: 3}
	idx2 := oci.Descriptor{MediaType: oci.MediaTypeIndex, Digest: digest.Digest(digestIdx2), Size: 4}
	if err := man.AppendPackPair(pack2, idx2); err != nil {
		t.Fatal(err)
	}
	if err := man.SetTimeline(pack2, idx2); err != nil {
		t.Fatal(err)
	}
	pairs, err := man.Timeline()
	if err != nil || len(pairs) != 1 {
		t.Fatalf("pairs=%v err=%v", pairs, err)
	}
}

func TestAppendPackPair(t *testing.T) {
	man := oci.NewManifest()
	pack := oci.Descriptor{
		MediaType: oci.MediaTypePackfile,
		Digest:    digest.Digest(digestPackA),
		Size:      1,
	}
	idx := oci.Descriptor{
		MediaType: oci.MediaTypeIndex,
		Digest:    digest.Digest(digestIdxB),
		Size:      2,
	}
	if err := man.AppendPackPair(pack, idx); err != nil {
		t.Fatal(err)
	}
	b, err := man.Marshal()
	if err != nil {
		t.Fatal(err)
	}
	var round oci.Manifest
	if err := json.Unmarshal(b, &round); err != nil {
		t.Fatal(err)
	}
	pairs, err := round.Timeline()
	if err != nil || len(pairs) != 1 {
		t.Fatalf("pairs=%v err=%v", pairs, err)
	}
}
