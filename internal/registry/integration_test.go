package registry_test

import (
	"context"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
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

// Integration tests use github.com/google/go-containerregistry/pkg/registry (in-process
// OCI registry) with registry.NewDiskBlobHandler backed by t.TempDir().

const (
	testTag     = "git"
	testMainRef = "refs/heads/main"
	testCommit1 = "1111111111111111111111111111111111111111"
	testCommit2 = "2222222222222222222222222222222222222222"
)

func TestGCRClient_PushFetchRoundtrip_DiskRegistry(t *testing.T) {
	ctx := context.Background()
	blobRoot := t.TempDir()
	srv := httptest.NewServer(gcrregistry.New(
		gcrregistry.WithBlobHandler(gcrregistry.NewDiskBlobHandler(blobRoot)),
	))
	t.Cleanup(srv.Close)

	repo, err := name.NewRepository(strings.TrimPrefix(srv.URL, "http://") + "/org/git-remote-oci")
	if err != nil {
		t.Fatal(err)
	}
	client := registry.NewGCRClient(repo, remote.WithAuth(authn.Anonymous))

	packPath, idxPath := writeFakePackPair(t)

	pusher := &push.Pusher{Client: client}
	if err := pusher.Push(ctx, push.Options{
		Tag: testTag,
		Updates: []push.RefUpdate{{
			Ref:    testMainRef,
			NewTip: testCommit1,
		}},
		Pack: push.PackFiles{PackPath: packPath, IdxPath: idxPath},
	}); err != nil {
		t.Fatalf("first push: %v", err)
	}

	assertBlobTree(t, blobRoot, 3) // config + pack + idx

	f := &fetch.Fetcher{Client: client}
	result, err := f.Fetch(ctx, fetch.Options{Tag: testTag})
	if err != nil {
		t.Fatal(err)
	}
	if got := result.Config.RefCommit(testMainRef); got != testCommit1 {
		t.Fatalf("config ref: got %q want %q", got, testCommit1)
	}
	if len(result.Pairs) != 1 {
		t.Fatalf("timeline pairs: got %d want 1", len(result.Pairs))
	}

	pack, idx, err := f.DownloadPair(ctx, result.Pairs[0], nil)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(string(pack), "PACK-test-data-") || !strings.HasPrefix(string(idx), "IDX-test-data-") {
		t.Fatalf("unexpected pack/idx bytes: %q / %q", pack, idx)
	}

	// Second push appends another pack pair and moves the branch tip.
	packPath2, idxPath2 := writeFakePackPair(t)
	if err := pusher.Push(ctx, push.Options{
		Tag: testTag,
		Updates: []push.RefUpdate{{
			Ref:    testMainRef,
			NewTip: testCommit2,
		}},
		Pack: push.PackFiles{PackPath: packPath2, IdxPath: idxPath2},
	}); err != nil {
		t.Fatalf("second push: %v", err)
	}

	result2, err := f.Fetch(ctx, fetch.Options{Tag: testTag})
	if err != nil {
		t.Fatal(err)
	}
	if got := result2.Config.RefCommit(testMainRef); got != testCommit2 {
		t.Fatalf("after second push: got %q want %q", got, testCommit2)
	}
	if len(result2.Pairs) != 2 {
		t.Fatalf("timeline pairs after append: got %d want 2", len(result2.Pairs))
	}

	assertBlobTree(t, blobRoot, 6) // 2 configs + 2 packs + 2 idx (unique pack payloads)

	// Shallow fetch returns only the newest pair.
	shallow, err := f.Fetch(ctx, fetch.Options{Tag: testTag, Depth: 1})
	if err != nil {
		t.Fatal(err)
	}
	if len(shallow.Pairs) != 1 {
		t.Fatalf("shallow pairs: got %d want 1", len(shallow.Pairs))
	}
	if shallow.Pairs[0].Pack.Digest != result2.Pairs[1].Pack.Digest {
		t.Fatalf("shallow pair should be newest pack layer")
	}
}

func TestGCRClient_IncrementalPushSquashClone(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not installed")
	}
	ctx := context.Background()
	blobRoot := t.TempDir()
	srv := httptest.NewServer(gcrregistry.New(
		gcrregistry.WithBlobHandler(gcrregistry.NewDiskBlobHandler(blobRoot)),
	))
	t.Cleanup(srv.Close)

	repoHost := strings.TrimPrefix(srv.URL, "http://")
	repo, err := name.NewRepository(repoHost + "/org/e2e-clone", name.Insecure)
	if err != nil {
		t.Fatal(err)
	}
	client := registry.NewGCRClient(repo, remote.WithAuth(authn.Anonymous))
	pusher := &push.Pusher{Client: client}
	squasher := &squash.Squasher{Client: client}
	f := &fetch.Fetcher{Client: client}

	const commits = 5
	bareDir, tips := makeLinearRepo(t, commits)
	remoteTip := ""
	for i, tip := range tips {
		var exclude []string
		if remoteTip != "" {
			exclude = []string{remoteTip}
		}
		packPath, idxPath, ok, err := git.PackObjects(bareDir, []string{tip}, exclude, nil)
		if err != nil || !ok {
			t.Fatalf("push %d: ok=%v err=%v", i, ok, err)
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

	got, err := f.Fetch(ctx, fetch.Options{Tag: testTag})
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Pairs) != commits {
		t.Fatalf("timeline before squash: got %d pairs want %d", len(got.Pairs), commits)
	}
	if got.Config.RefCommit(testMainRef) != tips[len(tips)-1] {
		t.Fatalf("remote tip before squash: got %s want %s", got.Config.RefCommit(testMainRef), tips[len(tips)-1])
	}

	res, err := squasher.Squash(ctx, squash.Options{Tag: testTag})
	if err != nil {
		t.Fatal(err)
	}
	if res.Skipped || res.PairsBefore != commits || res.PairsAfter != 1 {
		t.Fatalf("squash: %+v", res)
	}

	afterSquash, err := f.Fetch(ctx, fetch.Options{Tag: testTag})
	if err != nil {
		t.Fatal(err)
	}
	if len(afterSquash.Pairs) != 1 {
		t.Fatalf("timeline after squash: got %d pairs want 1", len(afterSquash.Pairs))
	}

	cloneBare := filepath.Join(t.TempDir(), "clone.git")
	if err := materializeFetchedRepo(ctx, t, f, afterSquash, cloneBare); err != nil {
		t.Fatal(err)
	}
	verifyClonedRepo(t, cloneBare, tips, commits)

	helperBin := buildGitRemoteOCI(t)
	cloneWT := filepath.Join(t.TempDir(), "clone-wt")
	remoteURL := "oci::" + repoHost + "/org/e2e-clone"
	env := append(os.Environ(), "PATH="+helperBin+string(os.PathListSeparator)+os.Getenv("PATH"))
	cmd := exec.Command("git", "clone", remoteURL, cloneWT)
	cmd.Env = env
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git clone: %v\n%s", err, out)
	}
	wantTip := tips[len(tips)-1]
	if out, err := exec.Command("git", "-C", cloneWT, "rev-parse", "HEAD").Output(); err != nil {
		t.Fatalf("clone rev-parse HEAD: %v", err)
	} else if got := strings.TrimSpace(string(out)); got != wantTip {
		t.Fatalf("clone HEAD: got %s want %s", got, wantTip)
	}
	if out, err := exec.Command("git", "-C", cloneWT, "log", "--oneline").Output(); err != nil {
		t.Fatalf("clone log: %v", err)
	} else if c := strings.Count(string(out), "\n"); c != commits {
		t.Fatalf("clone log lines: got %d want %d commits\n%s", c, commits, out)
	}
	for i := 0; i < commits; i++ {
		path := fmt.Sprintf("f%d", i)
		if out, err := exec.Command("git", "-C", cloneWT, "show", "HEAD~"+fmt.Sprintf("%d", commits-1-i)+":"+path).Output(); err != nil {
			t.Fatalf("clone show %s: %v", path, err)
		} else if want := fmt.Sprintf("v%d\n", i); string(out) != want {
			t.Fatalf("clone %s: got %q want %q", path, out, want)
		}
	}
}

// materializeFetchedRepo installs timeline packs and refs into a bare repository (fresh clone).
func materializeFetchedRepo(ctx context.Context, t *testing.T, f *fetch.Fetcher, result *fetch.Result, destBare string) error {
	t.Helper()
	if err := git.InitBare(destBare); err != nil {
		return err
	}
	tmp, err := os.MkdirTemp("", "git-remote-oci-materialize-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(tmp)

	for i, pair := range result.Pairs {
		pack, idx, err := f.DownloadPair(ctx, pair, nil)
		if err != nil {
			return err
		}
		packPath := filepath.Join(tmp, fmt.Sprintf("%d.pack", i))
		idxPath := filepath.Join(tmp, fmt.Sprintf("%d.idx", i))
		if err := os.WriteFile(packPath, pack, 0o644); err != nil {
			return err
		}
		if err := os.WriteFile(idxPath, idx, 0o644); err != nil {
			return err
		}
		if err := git.ImportPackPair(destBare, packPath, idxPath, i > 0); err != nil {
			return err
		}
	}
	for ref, oid := range result.Config.Refs {
		if err := git.UpdateRef(destBare, ref, oid); err != nil {
			return fmt.Errorf("update-ref %s: %w", ref, err)
		}
	}
	if result.Config.Head != "" {
		if err := git.SymbolicRef(destBare, result.Config.Head); err != nil {
			return err
		}
	}
	return nil
}

func verifyClonedRepo(t *testing.T, bareDir string, tips []string, commits int) {
	t.Helper()
	wantTip := tips[len(tips)-1]
	out, err := runGitOut(t, bareDir, "rev-parse", testMainRef)
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.TrimSpace(out); got != wantTip {
		t.Fatalf("cloned ref: got %s want %s", got, wantTip)
	}
	work := filepath.Join(t.TempDir(), "wt")
	if err := os.MkdirAll(work, 0o755); err != nil {
		t.Fatal(err)
	}
	logOut, err := runGitOut(t, bareDir, "log", "--oneline", testMainRef)
	if err != nil {
		t.Fatal(err)
	}
	if c := strings.Count(strings.TrimSpace(logOut), "\n")+1; c != commits {
		t.Fatalf("cloned log commits: got %d want %d\n%s", c, commits, logOut)
	}
	for i := 0; i < commits; i++ {
		path := fmt.Sprintf("f%d", i)
		show, err := runGitOut(t, bareDir, "show", fmt.Sprintf("%s:%s", tips[i], path))
		if err != nil {
			t.Fatalf("show %s: %v", path, err)
		}
		if want := fmt.Sprintf("v%d\n", i); show != want {
			t.Fatalf("%s content: got %q want %q", path, show, want)
		}
	}
}

func buildGitRemoteOCI(t *testing.T) string {
	t.Helper()
	root, err := exec.Command("go", "list", "-m", "-f", "{{.Dir}}").Output()
	if err != nil {
		t.Fatalf("module root: %v", err)
	}
	binDir := t.TempDir()
	dest := filepath.Join(binDir, "git-remote-oci")
	cmd := exec.Command("go", "build", "-o", dest, "./cmd/git-remote-oci")
	cmd.Dir = strings.TrimSpace(string(root))
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("build git-remote-oci: %v\n%s", err, out)
	}
	return binDir
}

func TestGCRClient_SquashCollapsesTimeline(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not installed")
	}
	ctx := context.Background()
	blobRoot := t.TempDir()
	srv := httptest.NewServer(gcrregistry.New(
		gcrregistry.WithBlobHandler(gcrregistry.NewDiskBlobHandler(blobRoot)),
	))
	t.Cleanup(srv.Close)

	repo, err := name.NewRepository(strings.TrimPrefix(srv.URL, "http://") + "/org/squash-test")
	if err != nil {
		t.Fatal(err)
	}
	client := registry.NewGCRClient(repo, remote.WithAuth(authn.Anonymous))
	pusher := &push.Pusher{Client: client}
	squasher := &squash.Squasher{Client: client}

	bareDir, tips := makeLinearRepo(t, 3)
	// First push: full history pack to the tip of commit 1.
	pack0, idx0, ok, err := git.PackObjects(bareDir, []string{tips[0]}, nil, nil)
	if err != nil || !ok {
		t.Fatalf("pack0: ok=%v err=%v", ok, err)
	}
	defer os.RemoveAll(filepath.Dir(pack0))
	if err := pusher.Push(ctx, push.Options{
		Tag:     testTag,
		Updates: []push.RefUpdate{{Ref: testMainRef, NewTip: tips[0]}},
		Pack:    push.PackFiles{PackPath: pack0, IdxPath: idx0},
	}); err != nil {
		t.Fatal(err)
	}
	// Second push: incremental pack for commits 2..3.
	pack1, idx1, ok, err := git.PackObjects(bareDir, []string{tips[2]}, []string{tips[0]}, nil)
	if err != nil || !ok {
		t.Fatalf("pack1: ok=%v err=%v", ok, err)
	}
	defer os.RemoveAll(filepath.Dir(pack1))
	if err := pusher.Push(ctx, push.Options{
		Tag:     testTag,
		Updates: []push.RefUpdate{{Ref: testMainRef, NewTip: tips[2]}},
		Pack:    push.PackFiles{PackPath: pack1, IdxPath: idx1},
	}); err != nil {
		t.Fatal(err)
	}

	res, err := squasher.Squash(ctx, squash.Options{Tag: testTag})
	if err != nil {
		t.Fatal(err)
	}
	if res.Skipped || res.PairsBefore != 2 || res.PairsAfter != 1 {
		t.Fatalf("squash result: %+v", res)
	}

	f := &fetch.Fetcher{Client: client}
	got, err := f.Fetch(ctx, fetch.Options{Tag: testTag})
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Pairs) != 1 {
		t.Fatalf("pairs after squash: %d", len(got.Pairs))
	}
	if got.Config.RefCommit(testMainRef) != tips[2] {
		t.Fatalf("tip after squash: %s want %s", got.Config.RefCommit(testMainRef), tips[2])
	}
}

func TestGCRClient_ManifestNotFound(t *testing.T) {
	ctx := context.Background()
	srv := httptest.NewServer(gcrregistry.New(
		gcrregistry.WithBlobHandler(gcrregistry.NewDiskBlobHandler(t.TempDir())),
	))
	t.Cleanup(srv.Close)

	repo, err := name.NewRepository(strings.TrimPrefix(srv.URL, "http://") + "/org/empty")
	if err != nil {
		t.Fatal(err)
	}
	client := registry.NewGCRClient(repo, remote.WithAuth(authn.Anonymous))

	_, _, err = client.GetManifest(ctx, testTag)
	if !registry.IsManifestNotFound(err) {
		t.Fatalf("got %v, want manifest not found", err)
	}
}

// makeLinearRepo returns a bare repo dir and tip oids for n linear commits.
func makeLinearRepo(t *testing.T, n int) (bareDir string, tips []string) {
	t.Helper()
	root := t.TempDir()
	bareDir = filepath.Join(root, "repo.git")
	work := filepath.Join(root, "wt")
	if err := os.MkdirAll(work, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := git.InitBare(bareDir); err != nil {
		t.Fatal(err)
	}
	runGitWork(t, bareDir, work, "config", "user.email", "t@t.com")
	runGitWork(t, bareDir, work, "config", "user.name", "t")
	for i := 0; i < n; i++ {
		if err := os.WriteFile(filepath.Join(work, fmt.Sprintf("f%d", i)), []byte(fmt.Sprintf("v%d\n", i)), 0o644); err != nil {
			t.Fatal(err)
		}
		runGitWork(t, bareDir, work, "add", fmt.Sprintf("f%d", i))
		runGitWork(t, bareDir, work, "commit", "-m", fmt.Sprintf("c%d", i))
		out, err := runGitOut(t, bareDir, "rev-parse", "HEAD")
		if err != nil {
			t.Fatal(err)
		}
		tips = append(tips, strings.TrimSpace(out))
	}
	return bareDir, tips
}

func runGitWork(t *testing.T, dir, work string, args ...string) {
	t.Helper()
	cmd := exec.Command("git", append([]string{"--git-dir", dir, "--work-tree", work}, args...)...)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
}

func runGitOut(t *testing.T, dir string, args ...string) (string, error) {
	t.Helper()
	cmd := exec.Command("git", append([]string{"--git-dir", dir}, args...)...)
	out, err := cmd.CombinedOutput()
	return string(out), err
}

var packSeq atomic.Uint64

func writeFakePackPair(t *testing.T) (packPath, idxPath string) {
	t.Helper()
	n := packSeq.Add(1)
	dir := t.TempDir()
	packPath = filepath.Join(dir, "test.pack")
	idxPath = filepath.Join(dir, "test.idx")
	pack := fmt.Sprintf("PACK-test-data-%d", n)
	idx := fmt.Sprintf("IDX-test-data-%d", n)
	if err := os.WriteFile(packPath, []byte(pack), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(idxPath, []byte(idx), 0o644); err != nil {
		t.Fatal(err)
	}
	return packPath, idxPath
}

// assertBlobTree checks that at least want distinct blob files exist under sha256/ in blobRoot.
func assertBlobTree(t *testing.T, blobRoot string, want int) {
	t.Helper()
	var count int
	err := filepath.WalkDir(blobRoot, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			return nil
		}
		if strings.Contains(path, string(filepath.Separator)+"sha256"+string(filepath.Separator)) {
			count++
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if count < want {
		t.Fatalf("on-disk blobs: got %d, want at least %d under %s", count, want, blobRoot)
	}
}
