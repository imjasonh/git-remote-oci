package registry_test

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/git-remote-oci/git-remote-oci/internal/fetch"
	"github.com/git-remote-oci/git-remote-oci/internal/git"
	"github.com/git-remote-oci/git-remote-oci/internal/push"
	"github.com/git-remote-oci/git-remote-oci/internal/registry"
	"github.com/git-remote-oci/git-remote-oci/internal/squash"
	"github.com/google/go-containerregistry/pkg/authn"
	"github.com/google/go-containerregistry/pkg/name"
	gcrregistry "github.com/google/go-containerregistry/pkg/registry"
	"github.com/google/go-containerregistry/pkg/v1/remote"
	"net/http/httptest"
)

func requireGit(t *testing.T) {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not installed")
	}
}

// newTestRegistry starts an in-process OCI registry and returns a client for repoPath.
func newTestRegistry(t *testing.T, repoPath string) (context.Context, registry.Client, string) {
	t.Helper()
	ctx := context.Background()
	blobRoot := t.TempDir()
	srv := httptest.NewServer(gcrregistry.New(
		gcrregistry.WithBlobHandler(gcrregistry.NewDiskBlobHandler(blobRoot)),
	))
	t.Cleanup(srv.Close)
	repoHost := strings.TrimPrefix(srv.URL, "http://")
	repo, err := name.NewRepository(repoHost+"/"+repoPath, name.Insecure)
	if err != nil {
		t.Fatal(err)
	}
	client := registry.NewGCRClient(repo, remote.WithAuth(authn.Anonymous))
	return ctx, client, repoHost
}

func gitRemoteEnv(helperBinDir string) []string {
	return append(os.Environ(), "PATH="+helperBinDir+string(os.PathListSeparator)+os.Getenv("PATH"))
}

func runGitDir(t *testing.T, dir string, env []string, args ...string) {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	if env != nil {
		cmd.Env = env
	}
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git %v (dir=%s): %v\n%s", args, dir, err, out)
	}
}

func runGitDirOut(t *testing.T, dir string, env []string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	if env != nil {
		cmd.Env = env
	}
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v (dir=%s): %v\n%s", args, dir, err, out)
	}
	return strings.TrimSpace(string(out))
}

func fileSize(t *testing.T, path string) int64 {
	t.Helper()
	st, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	return st.Size()
}

// pushIncrementalTimeline uploads one pack pair per tip with ^remote-tip excludes.
func pushIncrementalTimeline(t *testing.T, ctx context.Context, client registry.Client, bareDir string, tips []string) {
	t.Helper()
	pusher := &push.Pusher{Client: client}
	remoteTip := ""
	for i, tip := range tips {
		var exclude []string
		if remoteTip != "" {
			exclude = []string{remoteTip}
		}
		packPath, idxPath, ok, err := git.PackObjects(bareDir, []string{tip}, exclude, nil)
		if err != nil || !ok {
			t.Fatalf("pack %d: ok=%v err=%v", i, ok, err)
		}
		defer os.RemoveAll(filepath.Dir(packPath))
		if err := pusher.Push(ctx, push.Options{
			Tag:     testTag,
			Updates: []push.RefUpdate{{Ref: testMainRef, NewTip: tip}},
			Pack:    push.PackFiles{PackPath: packPath, IdxPath: idxPath},
		}); err != nil {
			t.Fatalf("push %d: %v", i, err)
		}
		remoteTip = tip
	}
}

func TestGCRClient_IncrementalPushMultiLayerTimeline(t *testing.T) {
	requireGit(t)
	ctx, client, _ := newTestRegistry(t, "org/incr-timeline")
	const n = 4
	bareDir, tips := makeLinearRepo(t, n)
	pushIncrementalTimeline(t, ctx, client, bareDir, tips)

	f := &fetch.Fetcher{Client: client}
	got, err := f.Fetch(ctx, fetch.Options{Tag: testTag})
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Pairs) != n {
		t.Fatalf("timeline pairs: got %d want %d", len(got.Pairs), n)
	}
	if got.Config.RefCommit(testMainRef) != tips[n-1] {
		t.Fatalf("remote tip: got %s want %s", got.Config.RefCommit(testMainRef), tips[n-1])
	}

	cloneBare := filepath.Join(t.TempDir(), "clone.git")
	if err := materializeFetchedRepo(ctx, t, f, got, cloneBare); err != nil {
		t.Fatal(err)
	}
	verifyClonedRepo(t, cloneBare, tips, n)

	// Each incremental pack should be smaller than a full pack to the same tip.
	remoteTip := ""
	for i, tip := range tips {
		var exclude []string
		if remoteTip != "" {
			exclude = []string{remoteTip}
		}
		incPack, _, ok, err := git.PackObjects(bareDir, []string{tip}, exclude, nil)
		if err != nil || !ok {
			t.Fatalf("inc pack %d: ok=%v err=%v", i, ok, err)
		}
		defer os.RemoveAll(filepath.Dir(incPack))
		fullPack, _, ok, err := git.PackObjects(bareDir, []string{tip}, nil, nil)
		if err != nil || !ok {
			t.Fatalf("full pack %d: ok=%v err=%v", i, ok, err)
		}
		defer os.RemoveAll(filepath.Dir(fullPack))
		if i > 0 && fileSize(t, incPack) >= fileSize(t, fullPack) {
			t.Fatalf("commit %d: incremental pack (%d) should be smaller than full (%d)",
				i, fileSize(t, incPack), fileSize(t, fullPack))
		}
		remoteTip = tip
	}
}

func TestGCRClient_ShallowFetchSelectsNewestPairs(t *testing.T) {
	requireGit(t)
	ctx, client, _ := newTestRegistry(t, "org/shallow-fetch")
	const n = 4
	bareDir, tips := makeLinearRepo(t, n)
	pushIncrementalTimeline(t, ctx, client, bareDir, tips)

	f := &fetch.Fetcher{Client: client}
	full, err := f.Fetch(ctx, fetch.Options{Tag: testTag})
	if err != nil {
		t.Fatal(err)
	}
	if len(full.Pairs) != n {
		t.Fatalf("full pairs: %d", len(full.Pairs))
	}

	for depth := 1; depth <= n-1; depth++ {
		shallow, err := f.Fetch(ctx, fetch.Options{Tag: testTag, Depth: fetch.Depth(depth)})
		if err != nil {
			t.Fatal(err)
		}
		if len(shallow.Pairs) != depth {
			t.Fatalf("depth %d: got %d pairs want %d", depth, len(shallow.Pairs), depth)
		}
		for j, pair := range shallow.Pairs {
			want := full.Pairs[len(full.Pairs)-depth+j]
			if pair.Pack.Digest != want.Pack.Digest {
				t.Fatalf("depth %d pair %d: pack digest %s want %s",
					depth, j, pair.Pack.Digest, want.Pack.Digest)
			}
		}
	}
	_ = tips
}

func TestGCRClient_ShallowCloneSquashedDepth1(t *testing.T) {
	requireGit(t)
	ctx, client, repoHost := newTestRegistry(t, "org/shallow-clone-squash")
	const n = 4
	bareDir, tips := makeLinearRepo(t, n)
	pushIncrementalTimeline(t, ctx, client, bareDir, tips)

	squasher := &squash.Squasher{Client: client}
	res, err := squasher.Squash(ctx, squash.Options{Tag: testTag})
	if err != nil {
		t.Fatal(err)
	}
	if res.Skipped || res.PairsAfter != 1 {
		t.Fatalf("squash: %+v", res)
	}

	helperBin := buildGitRemoteOCI(t)
	env := gitRemoteEnv(helperBin)
	remoteURL := "oci::" + repoHost + "/org/shallow-clone-squash"

	cloneRoot := t.TempDir()
	runGitDir(t, cloneRoot, env, "clone", "--depth", "1", remoteURL, "depth1")
	clone1 := filepath.Join(cloneRoot, "depth1")
	if got := runGitDirOut(t, clone1, env, "rev-parse", "HEAD"); got != tips[n-1] {
		t.Fatalf("depth-1 HEAD: got %s want %s", got, tips[n-1])
	}
	if c := runGitDirOut(t, clone1, env, "rev-list", "--count", "HEAD"); c != "1" {
		t.Fatalf("depth-1 rev-list --count: got %s want 1", c)
	}
	shallowFile := filepath.Join(clone1, ".git", "shallow")
	data, err := os.ReadFile(shallowFile)
	if err != nil {
		t.Fatalf("read shallow: %v", err)
	}
	if !strings.Contains(string(data), tips[n-1]) {
		t.Fatalf("shallow file missing tip %s: %q", tips[n-1], data)
	}
	if got := strings.TrimSpace(runGitDirOut(t, clone1, env, "show", fmt.Sprintf("HEAD:f%d", n-1))); got != fmt.Sprintf("v%d", n-1) {
		t.Fatalf("depth-1 tip file: got %q", got)
	}
}

func TestGCRClient_IncrementalPushViaGitRemote(t *testing.T) {
	requireGit(t)
	_, client, repoHost := newTestRegistry(t, "org/incr-git-push")
	helperBin := buildGitRemoteOCI(t)
	env := gitRemoteEnv(helperBin)

	root := t.TempDir()
	work := filepath.Join(root, "wt")
	if err := os.MkdirAll(work, 0o755); err != nil {
		t.Fatal(err)
	}
	runGitDir(t, work, env, "init")
	runGitDir(t, work, env, "remote", "add", "origin", "oci::"+repoHost+"/org/incr-git-push")
	runGitDir(t, work, env, "config", "user.email", "t@t.com")
	runGitDir(t, work, env, "config", "user.name", "t")

	const n = 3
	var tips []string
	for i := 0; i < n; i++ {
		if err := os.WriteFile(filepath.Join(work, fmt.Sprintf("f%d", i)), []byte(fmt.Sprintf("v%d\n", i)), 0o644); err != nil {
			t.Fatal(err)
		}
		runGitDir(t, work, env, "add", fmt.Sprintf("f%d", i))
		runGitDir(t, work, env, "commit", "-m", fmt.Sprintf("c%d", i))
		tips = append(tips, runGitDirOut(t, work, env, "rev-parse", "HEAD"))
		runGitDir(t, work, env, "push", "origin", "HEAD:refs/heads/main")
	}

	ctx := context.Background()
	f := &fetch.Fetcher{Client: client}
	got, err := f.Fetch(ctx, fetch.Options{Tag: testTag})
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Pairs) != n {
		t.Fatalf("timeline after %d git pushes: got %d pairs want %d", n, len(got.Pairs), n)
	}
	if got.Config.RefCommit(testMainRef) != tips[n-1] {
		t.Fatalf("remote tip: got %s want %s", got.Config.RefCommit(testMainRef), tips[n-1])
	}

	cloneBare := filepath.Join(t.TempDir(), "verify.git")
	if err := materializeFetchedRepo(ctx, t, f, got, cloneBare); err != nil {
		t.Fatal(err)
	}
	verifyClonedRepo(t, cloneBare, tips, n)
}
