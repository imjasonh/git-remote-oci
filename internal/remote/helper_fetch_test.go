package remote

import (
	"bytes"
	"strings"
	"testing"

	"github.com/git-remote-oci/git-remote-oci/internal/fetch"
)

func TestApplyFetchBatchOptionsDepth(t *testing.T) {
	h := &Helper{}
	h.applyFetchBatchOptions([]string{
		"option depth 2",
		"fetch abc refs/heads/main",
	})
	if h.Depth != fetch.Depth(2) {
		t.Fatalf("depth: got %d want 2", h.Depth)
	}
}

func TestParseFetchLineBatch(t *testing.T) {
	oid, ref, err := ParseFetchLine("fetch deadbeef refs/heads/main")
	if err != nil || oid != "deadbeef" || ref != "refs/heads/main" {
		t.Fatalf("got %q %q err=%v", oid, ref, err)
	}
}

func TestCapabilitiesIncludeFetch(t *testing.T) {
	h := &Helper{Out: &bytes.Buffer{}}
	if err := h.capabilities(); err != nil {
		t.Fatal(err)
	}
	out := h.Out.(*bytes.Buffer).String()
	if !strings.Contains(out, "fetch\n") {
		t.Fatalf("capabilities: %q", out)
	}
}
