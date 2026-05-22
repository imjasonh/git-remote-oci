// Package remote implements the git-remote-helper line protocol over OCI.
package remote

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/git-remote-oci/git-remote-oci/internal/fetch"
	"github.com/git-remote-oci/git-remote-oci/internal/git"
	"github.com/git-remote-oci/git-remote-oci/internal/oci"
	"github.com/git-remote-oci/git-remote-oci/internal/progress"
	"github.com/git-remote-oci/git-remote-oci/internal/push"
	"github.com/git-remote-oci/git-remote-oci/internal/registry"
	"github.com/git-remote-oci/git-remote-oci/internal/squash"
	"github.com/google/go-containerregistry/pkg/authn"
	"github.com/google/go-containerregistry/pkg/name"
	"github.com/google/go-containerregistry/pkg/v1/remote"
)

// Helper speaks git-remote-helper on stdin/stdout.
type Helper struct {
	In     io.Reader
	Out    io.Writer
	Err    io.Writer
	Repo   name.Repository
	Client registry.Client
	Tag              string
	Depth            fetch.Depth
	ProgressEnabled  bool
	rep              *progress.Reporter
}

// NewHelper wires registry I/O for the given remote URL.
func NewHelper(url string) (*Helper, error) {
	repo, err := ParseURL(url)
	if err != nil {
		return nil, err
	}
	return &Helper{
		In:     os.Stdin,
		Out:    os.Stdout,
		Err:    os.Stderr,
		Repo:   repo,
		Client: registry.NewGCRClient(repo,
			remote.WithAuthFromKeychain(authn.DefaultKeychain),
		),
		Tag:    ManifestTag(),
	}, nil
}

// Run processes commands until a blank line terminates the session.
func (h *Helper) Run() error {
	br := bufio.NewReader(h.In)
	for {
		line, err := br.ReadString('\n')
		if err != nil {
			if err == io.EOF {
				return nil
			}
			return err
		}
		line = strings.TrimRight(line, "\n")
		if line == "" {
			return nil
		}
		cmd, arg, _ := strings.Cut(line, " ")
		switch {
		case cmd == "capabilities":
			if err := h.capabilities(); err != nil {
				return err
			}
		case cmd == "list" || line == "list for-push":
			if err := h.list(); err != nil {
				return err
			}
		case cmd == "option":
			if err := h.option(arg); err != nil {
				return err
			}
		case cmd == "fetch":
			lines, err := readBatch(br, line)
			if err != nil {
				return err
			}
			if err := h.handleFetch(lines); err != nil {
				return err
			}
		case cmd == "push":
			lines, err := readBatch(br, line)
			if err != nil {
				return err
			}
			if err := h.handlePush(lines); err != nil {
				return err
			}
		case cmd == "squash":
			if err := h.handleSquash(); err != nil {
				return err
			}
		default:
			return fmt.Errorf("unsupported command %q", line)
		}
	}
}

func readBatch(br *bufio.Reader, first string) ([]string, error) {
	lines := []string{first}
	for {
		line, err := br.ReadString('\n')
		if err != nil {
			return nil, err
		}
		line = strings.TrimRight(line, "\n")
		if line == "" {
			return lines, nil
		}
		lines = append(lines, line)
	}
}

func (h *Helper) capabilities() error {
	_, err := fmt.Fprintf(h.Out, "push\nfetch\nsquash\noption\nprogress\n\n")
	return err
}

func (h *Helper) reporter() *progress.Reporter {
	if h.rep != nil {
		return h.rep
	}
	if h.ProgressEnabled || os.Getenv("GIT_REMOTE_OCI_PROGRESS") != "" {
		h.rep = progress.New(h.Err, progress.DefaultConfig())
	} else {
		h.rep = progress.Nop()
	}
	return h.rep
}

// Squash collapses the remote pack timeline into a single pack pair.
func (h *Helper) Squash(ctx context.Context) (*squash.Result, error) {
	s := &squash.Squasher{Client: h.Client}
	return s.Squash(ctx, squash.Options{Tag: h.Tag, Report: h.reporter()})
}

func (h *Helper) handleSquash() error {
	res, err := h.Squash(context.Background())
	if err != nil {
		_, _ = fmt.Fprintf(h.Out, "error %s\n\n", err.Error())
		return err
	}
	if res.Skipped {
		_, err = fmt.Fprintf(h.Out, "ok skipped %d pairs\n\n", res.PairsBefore)
		return err
	}
	_, err = fmt.Fprintf(h.Out, "ok squashed %d pairs to %d\n\n", res.PairsBefore, res.PairsAfter)
	return err
}

func (h *Helper) list() error {
	ctx := context.Background()
	cfg, err := h.loadConfig(ctx)
	if err != nil {
		if registry.IsManifestNotFound(err) {
			_, err = fmt.Fprintf(h.Out, "\n")
			return err
		}
		return err
	}
	for ref, oid := range cfg.Refs {
		if _, err := fmt.Fprintf(h.Out, "%s %s\n", oid, ref); err != nil {
			return err
		}
	}
	if cfg.Head != "" {
		if _, err := fmt.Fprintf(h.Out, "@%s HEAD\n", cfg.Head); err != nil {
			return err
		}
	}
	_, err = fmt.Fprintf(h.Out, "\n")
	return err
}

func (h *Helper) loadConfig(ctx context.Context) (*oci.RepoConfig, error) {
	raw, _, err := h.Client.GetManifest(ctx, h.Tag)
	if err != nil {
		return nil, err
	}
	man, err := oci.ParseManifest(raw)
	if err != nil {
		return nil, err
	}
	return h.loadConfigFromManifest(ctx, man)
}

func (h *Helper) option(arg string) error {
	key, val, _ := strings.Cut(arg, " ")
	switch key {
	case "depth":
		if val != "" {
			var d int
			if _, err := fmt.Sscanf(val, "%d", &d); err == nil && d > 0 {
				h.Depth = fetch.Depth(d)
			}
		}
		_, err := fmt.Fprintf(h.Out, "ok\n")
		return err
	case "progress":
		h.ProgressEnabled = true
		_, err := fmt.Fprintf(h.Out, "ok\n")
		return err
	case "verbosity", "cloning", "check-connectivity",
		"update-shallow", "refetch", "filter", "cas", "push-option",
		"atomic", "signed-tags", "object-format":
		_, err := fmt.Fprintf(h.Out, "ok\n")
		return err
	default:
		_, err := fmt.Fprintf(h.Out, "unsupported\n")
		return err
	}
}

func (h *Helper) applyFetchBatchOptions(lines []string) {
	for _, line := range lines {
		line = strings.TrimSpace(line)
		if !strings.HasPrefix(line, "option ") {
			continue
		}
		key, val, _ := strings.Cut(strings.TrimPrefix(line, "option "), " ")
		switch key {
		case "depth":
			if val != "" {
				var d int
				if _, err := fmt.Sscanf(val, "%d", &d); err == nil && d > 0 {
					h.Depth = fetch.Depth(d)
				}
			}
		case "progress":
			h.ProgressEnabled = true
		}
	}
}

func (h *Helper) handleFetch(lines []string) error {
	h.applyFetchBatchOptions(lines)
	ctx := context.Background()
	rep := h.reporter()
	rep.Phase("fetch from OCI")
	f := &fetch.Fetcher{Client: h.Client}
	result, err := f.Fetch(ctx, fetch.Options{Tag: h.Tag, Depth: h.Depth, Report: rep})
	if err != nil {
		if registry.IsManifestNotFound(err) {
			_, err = fmt.Fprintf(h.Out, "\n")
			return err
		}
		return err
	}

	packDir := filepath.Join(git.Dir(), "objects", "pack")
	if err := os.MkdirAll(packDir, 0o755); err != nil {
		return err
	}

	tmpImport, err := os.MkdirTemp("", "git-remote-oci-fetch-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(tmpImport)

	var lastInstalled string
	for i, pair := range result.Pairs {
		rep.Detail(fmt.Sprintf("timeline layer %d/%d", i+1, len(result.Pairs)))
		packData, idxData, err := f.DownloadPair(ctx, pair, rep)
		if err != nil {
			return err
		}
		rep.StartSpinner(fmt.Sprintf("install pack %d", i+1))
		packPath := filepath.Join(tmpImport, fmt.Sprintf("pack-%d.pack", i))
		idxPath := filepath.Join(tmpImport, fmt.Sprintf("pack-%d.idx", i))
		if err := os.WriteFile(packPath, packData, 0o644); err != nil {
			return err
		}
		if err := os.WriteFile(idxPath, idxData, 0o644); err != nil {
			return err
		}
		before, _ := filepath.Glob(filepath.Join(packDir, "pack-*.pack"))
		if err := git.ImportPackPair(git.Dir(), packPath, idxPath, i > 0); err != nil {
			rep.StopSpinner()
			return err
		}
		rep.StopSpinner()
		installed, err := newPackBasename(packDir, before)
		if err != nil {
			return err
		}
		lastInstalled = installed
	}

	// Git's fetch helper protocol only records one lock line per batch; extra
	// "lock" responses produce "also locked" warnings but do not break the clone.
	if lastInstalled != "" {
		if _, err := fmt.Fprintf(h.Out, "lock %s.keep\n", lastInstalled); err != nil {
			return err
		}
	}

	if h.Depth > 0 {
		seen := make(map[string]struct{})
		for _, line := range lines {
			if strings.HasPrefix(line, "option ") {
				continue
			}
			oid, _, err := ParseFetchLine(line)
			if err != nil {
				continue
			}
			if _, ok := seen[oid]; ok {
				continue
			}
			seen[oid] = struct{}{}
			boundary, err := git.ShallowBoundaryAtDepth(git.Dir(), oid, int(h.Depth))
			if err != nil {
				return err
			}
			if err := git.RegisterShallow(git.Dir(), boundary); err != nil {
				return err
			}
		}
	}

	_, err = fmt.Fprintf(h.Out, "\n")
	rep.Done("fetch complete")
	return err
}

func (h *Helper) handlePush(lines []string) error {
	ctx := context.Background()
	var specs []PushSpec
	for _, line := range lines {
		if strings.HasPrefix(line, "option ") {
			continue
		}
		if strings.HasPrefix(line, "push ") {
			spec, err := ParsePushLine(line)
			if err != nil {
				return err
			}
			specs = append(specs, spec)
		}
	}
	if len(specs) == 0 {
		_, err := fmt.Fprintf(h.Out, "\n")
		return err
	}

	state, err := h.loadRemoteState(ctx)
	if err != nil {
		return err
	}
	cfg := state.Config

	var updates []push.RefUpdate
	var include []string
	var exclude []string
	seenExclude := make(map[string]struct{})
	done := make(map[string]bool)

	for _, spec := range specs {
		if spec.Src == "" {
			updates = append(updates, push.RefUpdate{Ref: spec.Dst, NewTip: ""})
			done[spec.Dst] = true
			continue
		}

		tip, err := resolveRevision(spec.Src)
		if err != nil {
			_, _ = fmt.Fprintf(h.Out, "error %s %s\n", spec.Dst, err.Error())
			done[spec.Dst] = true
			continue
		}

		remoteTip := cfg.RefCommit(spec.Dst)
		if remoteTip != "" && remoteTip == tip {
			_, _ = fmt.Fprintf(h.Out, "ok %s\n", spec.Dst)
			done[spec.Dst] = true
			continue
		}
		if remoteTip != "" && !spec.Force {
			ok, err := git.IsAncestor(remoteTip, tip)
			if err != nil {
				return err
			}
			if !ok {
				_, _ = fmt.Fprintf(h.Out, "error %s non-fast forward\n", spec.Dst)
				done[spec.Dst] = true
				continue
			}
		}

		include = append(include, tip)
		// Force push replaces remote history; do not build a thin pack against the old tip.
		if remoteTip != "" && !spec.Force {
			has, err := git.ObjectExists(git.Dir(), remoteTip)
			if err != nil {
				return err
			}
			if has {
				if _, ok := seenExclude[remoteTip]; !ok {
					exclude = append(exclude, remoteTip)
					seenExclude[remoteTip] = struct{}{}
				}
			}
		}
		updates = append(updates, push.RefUpdate{Ref: spec.Dst, NewTip: tip})
	}

	rep := h.reporter()
	var packFiles push.PackFiles
	if len(include) > 0 {
		rep.Phase("pack objects")
		packPath, idxPath, ok, err := git.PackObjects(git.Dir(), include, exclude, rep)
		if err != nil {
			return err
		}
		if ok {
			packFiles = push.PackFiles{PackPath: packPath, IdxPath: idxPath}
			defer os.RemoveAll(filepath.Dir(packPath))
		}
	}

	if len(updates) > 0 {
		pusher := &push.Pusher{Client: h.Client}
		if err := pusher.Push(ctx, push.Options{
			Tag:     h.Tag,
			Updates: updates,
			Pack:    packFiles,
			Report:  rep,
			State:   state,
		}); err != nil {
			for _, u := range updates {
				if done[u.Ref] {
					continue
				}
				_, _ = fmt.Fprintf(h.Out, "error %s %s\n", u.Ref, err.Error())
				done[u.Ref] = true
			}
			_, _ = fmt.Fprintf(h.Out, "\n")
			return err
		}
	}

	for _, spec := range specs {
		if done[spec.Dst] {
			continue
		}
		_, _ = fmt.Fprintf(h.Out, "ok %s\n", spec.Dst)
	}

	_, err = fmt.Fprintf(h.Out, "\n")
	return err
}

func resolveRevision(src string) (string, error) {
	if len(src) == 40 && isHex(src) {
		return src, nil
	}
	return git.RevParse(src)
}

func isHex(s string) bool {
	for _, c := range s {
		if (c < '0' || c > '9') && (c < 'a' || c > 'f') && (c < 'A' || c > 'F') {
			return false
		}
	}
	return true
}

func (h *Helper) loadRemoteState(ctx context.Context) (*push.RemoteState, error) {
	raw, manifestDigest, err := h.Client.GetManifest(ctx, h.Tag)
	if err != nil {
		if registry.IsManifestNotFound(err) {
			man := oci.NewManifest()
			cfg := oci.NewRepoConfig("refs/heads/main")
			return &push.RemoteState{Manifest: man, Config: cfg}, nil
		}
		return nil, err
	}
	man, err := oci.ParseManifest(raw)
	if err != nil {
		return nil, err
	}
	cfg, err := h.loadConfigFromManifest(ctx, man)
	if err != nil {
		return nil, err
	}
	return &push.RemoteState{
		Manifest:       man,
		Config:         cfg,
		ManifestDigest: manifestDigest,
	}, nil
}

func (h *Helper) loadConfigFromManifest(ctx context.Context, man *oci.Manifest) (*oci.RepoConfig, error) {
	rc, err := h.Client.GetBlob(ctx, man.Config.Digest)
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

// newPackBasename returns the pack-* name of a pack file added since beforeGlob.
func newPackBasename(packDir string, beforeGlob []string) (string, error) {
	before := make(map[string]struct{}, len(beforeGlob))
	for _, p := range beforeGlob {
		before[p] = struct{}{}
	}
	after, err := filepath.Glob(filepath.Join(packDir, "pack-*.pack"))
	if err != nil {
		return "", err
	}
	for _, p := range after {
		if _, ok := before[p]; !ok {
			return strings.TrimSuffix(filepath.Base(p), ".pack"), nil
		}
	}
	if len(after) == 0 {
		return "", fmt.Errorf("fetch: no pack installed under %s", packDir)
	}
	return strings.TrimSuffix(filepath.Base(after[len(after)-1]), ".pack"), nil
}

// Main is the entry for cmd/git-remote-oci.
func Main() error {
	args := os.Args[1:]
	url := ""
	switch len(args) {
	case 1:
		url = args[0]
	case 2:
		url = args[1]
	default:
		return fmt.Errorf("usage: git-remote-oci <repository> [<url>]")
	}
	h, err := NewHelper(url)
	if err != nil {
		return err
	}
	return h.Run()
}
