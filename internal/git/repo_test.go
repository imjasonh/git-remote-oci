package git_test

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/git-remote-oci/git-remote-oci/internal/git"
)

func TestImportPackPairAndPackAll(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not installed")
	}
	src, tips := makeLinearRepoForTest(t, 2)
	pack0, idx0, ok, err := git.PackObjects(src, []string{tips[0]}, nil, nil)
	if err != nil || !ok {
		t.Fatalf("pack0: ok=%v err=%v", ok, err)
	}
	defer os.RemoveAll(filepath.Dir(pack0))
	pack1, idx1, ok, err := git.PackObjects(src, []string{tips[1]}, []string{tips[0]}, nil)
	if err != nil || !ok {
		t.Fatalf("pack1: ok=%v err=%v", ok, err)
	}
	defer os.RemoveAll(filepath.Dir(pack1))

	dst := filepath.Join(t.TempDir(), "dst.git")
	if err := git.InitBare(dst); err != nil {
		t.Fatal(err)
	}
	if err := git.ImportPackPair(dst, pack0, idx0, false); err != nil {
		t.Fatal(err)
	}
	if err := git.ImportPackPair(dst, pack1, idx1, true); err != nil {
		t.Fatal(err)
	}
	ok0, err := git.ObjectExists(dst, tips[0])
	if err != nil || !ok0 {
		t.Fatalf("tip0 after pack0: ok=%v err=%v", ok0, err)
	}
	ok1, err := git.ObjectExists(dst, tips[1])
	if err != nil || !ok1 {
		t.Fatalf("tip1 after pack1: ok=%v err=%v", ok1, err)
	}
	if err := git.UpdateRef(dst, "refs/heads/main", tips[1]); err != nil {
		t.Fatal(err)
	}
	pack2, idx2, err := git.RepackAll(dst)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(pack2); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(idx2); err != nil {
		t.Fatal(err)
	}
}

func TestShallowBoundary(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not installed")
	}
	src, tips := makeLinearRepoForTest(t, 3)
	pack0, idx0, ok, err := git.PackObjects(src, []string{tips[2]}, []string{tips[1]}, nil)
	if err != nil || !ok {
		t.Fatalf("pack: ok=%v err=%v", ok, err)
	}
	defer os.RemoveAll(filepath.Dir(pack0))
	dst := filepath.Join(t.TempDir(), "dst.git")
	if err := git.InitBare(dst); err != nil {
		t.Fatal(err)
	}
	if err := git.ImportPackPair(dst, pack0, idx0, false); err != nil {
		t.Fatal(err)
	}
	if ok, _ := git.ObjectExists(dst, tips[1]); ok {
		t.Fatalf("incremental pack should not include parent %s", tips[1])
	}
	boundary, need, err := git.ShallowBoundary(dst, tips[2], 1)
	if err != nil || !need || boundary != tips[2] {
		t.Fatalf("depth 1: boundary=%s need=%v err=%v", boundary, need, err)
	}
}

func makeLinearRepoForTest(t *testing.T, n int) (bareDir string, tips []string) {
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
