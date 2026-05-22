package fetch

import (
	"testing"

	"github.com/git-remote-oci/git-remote-oci/internal/oci"
	"github.com/opencontainers/go-digest"
)

func TestSelectPairs(t *testing.T) {
	pairs := []oci.PackIndexPair{
		{Pack: oci.Descriptor{Digest: digest.Digest("sha256:01")}},
		{Pack: oci.Descriptor{Digest: digest.Digest("sha256:02")}},
		{Pack: oci.Descriptor{Digest: digest.Digest("sha256:03")}},
		{Pack: oci.Descriptor{Digest: digest.Digest("sha256:04")}},
	}
	all := selectPairs(pairs, 0)
	if len(all) != 4 {
		t.Fatalf("depth 0: got %d want 4", len(all))
	}
	tail := selectPairs(pairs, 2)
	if len(tail) != 2 {
		t.Fatalf("depth 2: got %d want 2", len(tail))
	}
	if tail[0].Pack.Digest != pairs[2].Pack.Digest || tail[1].Pack.Digest != pairs[3].Pack.Digest {
		t.Fatalf("depth 2: wrong tail pairs %+v", tail)
	}
}
