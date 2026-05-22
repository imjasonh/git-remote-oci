// Package squash collapses the OCI pack timeline into a single pack/index pair.
package squash

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/git-remote-oci/git-remote-oci/internal/fetch"
	"github.com/git-remote-oci/git-remote-oci/internal/git"
	"github.com/git-remote-oci/git-remote-oci/internal/oci"
	"github.com/git-remote-oci/git-remote-oci/internal/progress"
	"github.com/git-remote-oci/git-remote-oci/internal/push"
	"github.com/git-remote-oci/git-remote-oci/internal/registry"
	"golang.org/x/sync/errgroup"
)

const maxParallelDownloads = 8

// Options configures a squash operation.
type Options struct {
	Tag    string
	Report *progress.Reporter
}

// Result summarizes a squash run.
type Result struct {
	Skipped     bool
	PairsBefore int
	PairsAfter  int
}

// Squasher repacks the remote timeline in-process and publishes one new layer pair.
type Squasher struct {
	Client registry.Client
}

// Squash downloads all timeline packs, repacks them locally, and replaces manifest layers.
func (s *Squasher) Squash(ctx context.Context, opt Options) (*Result, error) {
	rep := opt.Report
	if rep == nil {
		rep = progress.Nop()
	}

	rep.Phase("read remote manifest")
	rep.StartSpinner("fetching manifest and config")
	raw, manifestDigest, err := s.Client.GetManifest(ctx, opt.Tag)
	if err != nil {
		rep.StopSpinner()
		return nil, fmt.Errorf("get manifest: %w", err)
	}
	man, err := oci.ParseManifest(raw)
	if err != nil {
		rep.StopSpinner()
		return nil, err
	}
	f := &fetch.Fetcher{Client: s.Client}
	cfg, err := f.LoadConfig(ctx, man)
	if err != nil {
		rep.StopSpinner()
		return nil, err
	}
	pairs, err := man.Timeline()
	if err != nil {
		rep.StopSpinner()
		return nil, err
	}
	rep.StopSpinner()

	before := len(pairs)
	if before <= 1 {
		rep.Detail(fmt.Sprintf("timeline has %d pair(s); nothing to squash", before))
		return &Result{Skipped: true, PairsBefore: before, PairsAfter: before}, nil
	}

	work, err := os.MkdirTemp("", "git-remote-oci-squash-")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(work)

	bareDir := filepath.Join(work, "repo.git")
	if err := git.InitBare(bareDir); err != nil {
		return nil, err
	}

	rep.Phase("download timeline")
	rep.Detail(fmt.Sprintf("downloading %d layer(s) in parallel", before))
	layers, err := downloadTimelineParallel(ctx, f, work, pairs, rep)
	if err != nil {
		return nil, err
	}
	for i, layer := range layers {
		if err := git.ImportPackPair(bareDir, layer.packPath, layer.idxPath, i > 0); err != nil {
			return nil, fmt.Errorf("import pack %d: %w", i, err)
		}
	}
	for ref, oid := range cfg.Refs {
		if err := git.UpdateRef(bareDir, ref, oid); err != nil {
			return nil, fmt.Errorf("update-ref %s: %w", ref, err)
		}
	}
	if cfg.Head != "" {
		if err := git.SymbolicRef(bareDir, cfg.Head); err != nil {
			return nil, err
		}
	}

	rep.Phase("repack objects")
	rep.StartSpinner("git repack -a")
	packPath, idxPath, err := git.RepackAll(bareDir)
	rep.StopSpinner()
	if err != nil {
		return nil, err
	}

	packDesc, idxDesc, err := uploadPair(ctx, s.Client, packPath, idxPath, rep)
	if err != nil {
		return nil, err
	}
	if err := man.SetTimeline(packDesc, idxDesc); err != nil {
		return nil, err
	}
	if man.Annotations == nil {
		man.Annotations = make(map[string]string)
	}
	man.Annotations[oci.AnnotationCreated] = time.Now().UTC().Format(time.RFC3339)
	man.Annotations[oci.AnnotationHelperVersion] = push.HelperVersion

	newRaw, err := man.Marshal()
	if err != nil {
		return nil, err
	}
	rep.StartSpinner("committing manifest (If-Match)")
	_, err = s.Client.PutManifest(ctx, opt.Tag, newRaw, manifestDigest)
	rep.StopSpinner()
	if err != nil {
		return nil, fmt.Errorf("put manifest: %w", err)
	}
	rep.Done("squash complete")
	return &Result{Skipped: false, PairsBefore: before, PairsAfter: 1}, nil
}

type layerFiles struct {
	packPath string
	idxPath  string
}

func downloadTimelineParallel(ctx context.Context, f *fetch.Fetcher, work string, pairs []oci.PackIndexPair, rep *progress.Reporter) ([]layerFiles, error) {
	n := len(pairs)
	out := make([]layerFiles, n)
	bars := progress.NewParallelBars(rep)
	sem := make(chan struct{}, maxParallelDownloads)
	if cap(sem) > n {
		sem = make(chan struct{}, n)
	}
	g, ctx := errgroup.WithContext(ctx)
	for i, pair := range pairs {
		i, pair := i, pair
		g.Go(func() error {
			sem <- struct{}{}
			defer func() { <-sem }()

			packLabel := fmt.Sprintf("layer %d/%d packfile", i+1, n)
			idxLabel := fmt.Sprintf("layer %d/%d index", i+1, n)
			packID := fmt.Sprintf("layer-%d-pack", i)
			idxID := fmt.Sprintf("layer-%d-idx", i)

			var pack, idx []byte
			g2, ctx2 := errgroup.WithContext(ctx)
			g2.Go(func() error {
				var err error
				pack, err = f.ReadBlobTracked(ctx2, pair.Pack.Digest, pair.Pack.Size, bars, packID, packLabel)
				return err
			})
			g2.Go(func() error {
				var err error
				idx, err = f.ReadBlobTracked(ctx2, pair.Idx.Digest, pair.Idx.Size, bars, idxID, idxLabel)
				return err
			})
			if err := g2.Wait(); err != nil {
				return err
			}

			packPath, idxPath, err := writePairToDisk(work, i, pack, idx)
			if err != nil {
				return err
			}
			out[i] = layerFiles{packPath: packPath, idxPath: idxPath}
			return nil
		})
	}
	if err := g.Wait(); err != nil {
		return nil, err
	}
	return out, nil
}

func writePairToDisk(dir string, i int, pack, idx []byte) (packPath, idxPath string, err error) {
	packPath = filepath.Join(dir, fmt.Sprintf("%d.pack", i))
	idxPath = filepath.Join(dir, fmt.Sprintf("%d.idx", i))
	if err := os.WriteFile(packPath, pack, 0o644); err != nil {
		return "", "", err
	}
	if err := os.WriteFile(idxPath, idx, 0o644); err != nil {
		return "", "", err
	}
	return packPath, idxPath, nil
}

func uploadPair(ctx context.Context, c registry.Client, packPath, idxPath string, rep *progress.Reporter) (pack, idx oci.Descriptor, err error) {
	rep.Phase("upload squashed pack")
	rep.Detail(fmt.Sprintf("packfile %s, index %s", progress.FileSizeLabel(packPath), progress.FileSizeLabel(idxPath)))

	bars := progress.NewParallelBars(rep)
	const packSlot = "squash-pack"
	const idxSlot = "squash-idx"
	bars.Register(packSlot, "packfile", progress.FileSize(packPath))
	bars.Register(idxSlot, "pack index", progress.FileSize(idxPath))

	var packDesc, idxDesc oci.Descriptor
	g, ctx := errgroup.WithContext(ctx)
	g.Go(func() error {
		var uploadErr error
		packDesc, uploadErr = c.UploadFile(ctx, oci.MediaTypePackfile, packPath)
		bars.Finish(packSlot)
		return uploadErr
	})
	g.Go(func() error {
		var uploadErr error
		idxDesc, uploadErr = c.UploadFile(ctx, oci.MediaTypeIndex, idxPath)
		bars.Finish(idxSlot)
		return uploadErr
	})
	if err := g.Wait(); err != nil {
		return oci.Descriptor{}, oci.Descriptor{}, err
	}
	rep.Detail(fmt.Sprintf("packfile → %s", progress.ShortDigest(packDesc.Digest.String())))
	rep.Detail(fmt.Sprintf("pack index → %s", progress.ShortDigest(idxDesc.Digest.String())))
	return packDesc, idxDesc, nil
}
