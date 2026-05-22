// Package push implements the four-phase OCI push lifecycle.
package push

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"time"

	"github.com/git-remote-oci/git-remote-oci/internal/oci"
	"github.com/git-remote-oci/git-remote-oci/internal/progress"
	"github.com/git-remote-oci/git-remote-oci/internal/registry"
	"github.com/opencontainers/go-digest"
	"golang.org/x/sync/errgroup"
)

const HelperVersion = "v0.1.0"

// PackFiles are transient paths produced by git pack-objects.
type PackFiles struct {
	PackPath string
	IdxPath  string
}

// RefUpdate sets one ref to a new tip in the config blob.
type RefUpdate struct {
	Ref    string
	NewTip string
}

// Options configures a push against an OCI tag.
type Options struct {
	Tag     string
	Updates []RefUpdate
	Pack    PackFiles // optional; empty PackPath skips blob upload
	Report  *progress.Reporter
	// State, when set, skips re-fetching manifest and config from the registry.
	State *RemoteState
}

// Pusher runs Phase 1–4 against a registry Client.
type Pusher struct {
	Client registry.Client
}

// Push executes exploration, optional blob upload, config update, and atomic manifest swap.
func (p *Pusher) Push(ctx context.Context, opt Options) error {
	rep := opt.Report
	if rep == nil {
		rep = progress.Nop()
	}

	var man *oci.Manifest
	var cfg *oci.RepoConfig
	var manifestDigest digest.Digest
	if opt.State != nil {
		man = opt.State.Manifest
		cfg = opt.State.Config
		manifestDigest = opt.State.ManifestDigest
		rep.Detail("using preloaded remote state")
	} else {
		err := rep.Timed("read remote manifest", func() error {
			rep.Phase("read remote manifest")
			rep.StartSpinner("fetching manifest and config")
			var loadErr error
			man, cfg, manifestDigest, loadErr = p.loadState(ctx, opt.Tag)
			rep.StopSpinner()
			return loadErr
		})
		if err != nil {
			return err
		}
	}

	var packDesc, idxDesc oci.Descriptor
	if opt.Pack.PackPath != "" {
		var err error
		err = rep.Timed("upload pack timeline", func() error {
			rep.Phase("upload pack timeline")
			packDesc, idxDesc, err = p.uploadPackPair(ctx, opt.Pack, rep)
			return err
		})
		if err != nil {
			return fmt.Errorf("phase 3 upload blobs: %w", err)
		}
	}

	for _, u := range opt.Updates {
		cfg.SetRef(u.Ref, u.NewTip)
	}

	rep.Phase("publish repository state")
	var newCfgDesc oci.Descriptor
	err := rep.Timed("upload config", func() error {
		rep.StartSpinner("uploading ref database")
		cfgBytes, marshalErr := cfg.Marshal()
		if marshalErr != nil {
			rep.StopSpinner()
			return marshalErr
		}
		var uploadErr error
		newCfgDesc, uploadErr = p.uploadConfig(ctx, cfgBytes, rep, "config")
		rep.StopSpinner()
		return uploadErr
	})
	if err != nil {
		return fmt.Errorf("phase 4 upload config: %w", err)
	}
	man.Config = newCfgDesc
	if opt.Pack.PackPath != "" {
		if err := man.AppendPackPair(packDesc, idxDesc); err != nil {
			return err
		}
	}
	if man.Annotations == nil {
		man.Annotations = make(map[string]string)
	}
	man.Annotations[oci.AnnotationCreated] = time.Now().UTC().Format(time.RFC3339)
	man.Annotations[oci.AnnotationHelperVersion] = HelperVersion

	newRaw, err := man.Marshal()
	if err != nil {
		return err
	}
	err = rep.Timed("put manifest", func() error {
		rep.StartSpinner("committing manifest (If-Match)")
		_, putErr := p.Client.PutManifest(ctx, opt.Tag, newRaw, manifestDigest)
		rep.StopSpinner()
		return putErr
	})
	if err != nil {
		return fmt.Errorf("phase 4 put manifest: %w", err)
	}
	rep.Done("push complete")
	return nil
}

func (p *Pusher) loadState(ctx context.Context, tag string) (*oci.Manifest, *oci.RepoConfig, digest.Digest, error) {
	raw, manifestDigest, err := p.Client.GetManifest(ctx, tag)
	if errors.Is(err, registry.ErrManifestNotFound) || registry.IsManifestNotFound(err) {
		man := oci.NewManifest()
		head := "refs/heads/main"
		cfg := oci.NewRepoConfig(head)
		return man, cfg, "", nil
	}
	if err != nil {
		return nil, nil, "", fmt.Errorf("phase 1 get manifest: %w", err)
	}
	man, err := oci.ParseManifest(raw)
	if err != nil {
		return nil, nil, "", fmt.Errorf("phase 1 parse manifest: %w", err)
	}
	cfg, err := p.loadConfig(ctx, man)
	if err != nil {
		return nil, nil, "", fmt.Errorf("phase 1 load config: %w", err)
	}
	return man, cfg, manifestDigest, nil
}

func (p *Pusher) loadConfig(ctx context.Context, man *oci.Manifest) (*oci.RepoConfig, error) {
	rc, err := p.Client.GetBlob(ctx, man.Config.Digest)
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

func (p *Pusher) uploadPackPair(ctx context.Context, files PackFiles, rep *progress.Reporter) (pack, idx oci.Descriptor, err error) {
	rep.Detail(fmt.Sprintf("packfile %s, index %s", progress.FileSizeLabel(files.PackPath), progress.FileSizeLabel(files.IdxPath)))
	rep.StartSpinner("uploading packfile and index")
	defer rep.StopSpinner()

	g, ctx := errgroup.WithContext(ctx)
	g.Go(func() error {
		var uploadErr error
		pack, uploadErr = p.uploadFile(ctx, files.PackPath, oci.MediaTypePackfile, rep, "packfile")
		return uploadErr
	})
	g.Go(func() error {
		var uploadErr error
		idx, uploadErr = p.uploadFile(ctx, files.IdxPath, oci.MediaTypeIndex, rep, "pack index")
		return uploadErr
	})
	if err := g.Wait(); err != nil {
		return oci.Descriptor{}, oci.Descriptor{}, err
	}
	return pack, idx, nil
}

func (p *Pusher) uploadFile(ctx context.Context, path, mediaType string, rep *progress.Reporter, label string) (oci.Descriptor, error) {
	desc, err := p.Client.UploadFile(ctx, mediaType, path)
	if err != nil {
		return oci.Descriptor{}, err
	}
	rep.Detail(fmt.Sprintf("%s → %s (%s)", label, progress.ShortDigest(desc.Digest.String()), progress.FileSizeLabel(path)))
	return desc, nil
}

func (p *Pusher) uploadConfig(ctx context.Context, data []byte, rep *progress.Reporter, label string) (oci.Descriptor, error) {
	cr := progress.CountingReader(bytes.NewReader(data), int64(len(data)), rep, label)
	desc, err := p.Client.Upload(ctx, oci.MediaTypeRepoConfig, cr, int64(len(data)))
	if err != nil {
		return oci.Descriptor{}, err
	}
	rep.ByteFinish(label)
	return desc, nil
}
