// Package fetch implements manifest-aware clone/pull with timeline selection.
package fetch

import (
	"context"
	"fmt"
	"io"

	"github.com/git-remote-oci/git-remote-oci/internal/oci"
	"github.com/git-remote-oci/git-remote-oci/internal/progress"
	"github.com/git-remote-oci/git-remote-oci/internal/registry"
	"github.com/opencontainers/go-digest"
)

// Depth controls how many timeline pairs to materialize.
// Depth <= 0 means full history (all pairs in order).
type Depth int

// Options configures a fetch from an OCI tag.
type Options struct {
	Tag    string
	Depth  Depth
	Report *progress.Reporter
}

// Fetcher downloads pack/index pairs and config for git object import.
type Fetcher struct {
	Client registry.Client
}

// Result holds blobs to feed into git fast-import or index-pack.
type Result struct {
	Config *oci.RepoConfig
	Pairs  []oci.PackIndexPair
}

// Fetch runs Phase-1-style discovery and selective layer download.
func (f *Fetcher) Fetch(ctx context.Context, opt Options) (*Result, error) {
	rep := opt.Report
	if rep == nil {
		rep = progress.Nop()
	}
	rep.StartSpinner("read OCI manifest")
	raw, _, err := f.Client.GetManifest(ctx, opt.Tag)
	rep.StopSpinner()
	if err != nil {
		if registry.IsManifestNotFound(err) {
			return &Result{Config: oci.NewRepoConfig("refs/heads/main"), Pairs: nil}, nil
		}
		return nil, fmt.Errorf("get manifest: %w", err)
	}
	man, err := oci.ParseManifest(raw)
	if err != nil {
		return nil, err
	}
	cfg, err := f.loadConfig(ctx, man)
	if err != nil {
		return nil, err
	}
	pairs, err := man.Timeline()
	if err != nil {
		return nil, err
	}
	pairs = selectPairs(pairs, opt.Depth)
	rep.Detail(fmt.Sprintf("timeline: %d pack pair(s)", len(pairs)))
	return &Result{Config: cfg, Pairs: pairs}, nil
}

// DownloadPair fetches pack and idx bytes for one timeline entry.
func (f *Fetcher) DownloadPair(ctx context.Context, pair oci.PackIndexPair, rep *progress.Reporter) (pack, idx []byte, err error) {
	if rep == nil {
		rep = progress.Nop()
	}
	rep.StartSpinner("download packfile " + progress.ShortDigest(pair.Pack.Digest.String()))
	pack, err = f.readBlob(ctx, pair.Pack.Digest, pair.Pack.Size, rep, "packfile")
	rep.StopSpinner()
	if err != nil {
		return nil, nil, fmt.Errorf("pack %s: %w", pair.Pack.Digest, err)
	}
	rep.StartSpinner("download pack index " + progress.ShortDigest(pair.Idx.Digest.String()))
	idx, err = f.readBlob(ctx, pair.Idx.Digest, pair.Idx.Size, rep, "pack index")
	rep.StopSpinner()
	if err != nil {
		return nil, nil, fmt.Errorf("idx %s: %w", pair.Idx.Digest, err)
	}
	return pack, idx, nil
}

// LoadConfig reads the repo config blob referenced by man.
func (f *Fetcher) LoadConfig(ctx context.Context, man *oci.Manifest) (*oci.RepoConfig, error) {
	return f.loadConfig(ctx, man)
}

func (f *Fetcher) loadConfig(ctx context.Context, man *oci.Manifest) (*oci.RepoConfig, error) {
	rc, err := f.Client.GetBlob(ctx, man.Config.Digest)
	if err != nil {
		return nil, err
	}
	defer rc.Close()
	data, err := io.ReadAll(rc)
	if err != nil {
		return nil, err
	}
	return oci.ParseRepoConfig(data)
}

func (f *Fetcher) readBlob(ctx context.Context, d digest.Digest, size int64, rep *progress.Reporter, label string) ([]byte, error) {
	rc, err := f.Client.GetBlob(ctx, d)
	if err != nil {
		return nil, err
	}
	defer rc.Close()
	cr := progress.CountingReader(rc, size, rep, label)
	data, err := io.ReadAll(cr)
	if err == nil && size > 0 && label != "" {
		rep.ByteFinish(label)
	}
	return data, err
}

// ReadBlobTracked downloads a blob and drives parallel progress bars.
func (f *Fetcher) ReadBlobTracked(ctx context.Context, d digest.Digest, size int64, bars *progress.ParallelBars, slotID, label string) ([]byte, error) {
	rc, err := f.Client.GetBlob(ctx, d)
	if err != nil {
		return nil, err
	}
	defer rc.Close()
	cr := bars.Reader(rc, size, slotID, label)
	data, err := io.ReadAll(cr)
	if err == nil {
		bars.Finish(slotID)
	}
	return data, err
}

// IndicesOnly downloads idx blobs for every pair (diagnostics / object presence checks).
func (f *Fetcher) IndicesOnly(ctx context.Context, pairs []oci.PackIndexPair) ([][]byte, error) {
	out := make([][]byte, 0, len(pairs))
	for _, pair := range pairs {
		idx, err := f.readBlob(ctx, pair.Idx.Digest, pair.Idx.Size, nil, "")
		if err != nil {
			return nil, err
		}
		out = append(out, idx)
	}
	return out, nil
}

// selectPairs returns oldest→newest subset: all layers, or only the last N pairs.
func selectPairs(pairs []oci.PackIndexPair, depth Depth) []oci.PackIndexPair {
	if depth <= 0 || int(depth) >= len(pairs) {
		return pairs
	}
	n := int(depth)
	return pairs[len(pairs)-n:]
}
