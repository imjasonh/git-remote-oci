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

func TestPackObjects(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not installed")
	}
	dir := t.TempDir()
	work := filepath.Join(dir, "wt")
	if err := os.MkdirAll(work, 0o755); err != nil {
		t.Fatal(err)
	}
	runGitDir(t, dir, "init", "--bare")
	runGitWork(t, dir, work, "config", "user.email", "t@t.com")
	runGitWork(t, dir, work, "config", "user.name", "t")
	writeFile(t, filepath.Join(work, "f"), "hello\n")
	runGitWork(t, dir, work, "add", "f")
	runGitWork(t, dir, work, "commit", "-m", "init")
	t.Setenv("GIT_DIR", dir)

	tip, err := git.RevParse("HEAD")
	if err != nil {
		t.Fatal(err)
	}
	out, err := runGitOut(t, dir, "rev-list", "--objects", tip)
	if err != nil || strings.TrimSpace(out) == "" {
		t.Fatalf("rev-list empty: %q err=%v", out, err)
	}
	pack, idx, ok, err := git.PackObjects(dir, []string{tip}, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if !ok {
		t.Fatalf("expected pack files for tip %s", tip)
	}
	defer os.RemoveAll(filepath.Dir(pack))
	if _, err := os.Stat(pack); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(idx); err != nil {
		t.Fatal(err)
	}
}

func TestPackObjectsThinIndexWithSourceRepo(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not installed")
	}
	dir := t.TempDir()
	work := filepath.Join(dir, "wt")
	if err := os.MkdirAll(work, 0o755); err != nil {
		t.Fatal(err)
	}
	runGitDir(t, dir, "init", "--bare")
	runGitWork(t, dir, work, "config", "user.email", "t@t.com")
	runGitWork(t, dir, work, "config", "user.name", "t")
	writeFile(t, filepath.Join(work, "f"), "a\n")
	runGitWork(t, dir, work, "add", "f")
	runGitWork(t, dir, work, "commit", "-m", "1")
	tip0, _ := runGitOut(t, dir, "rev-parse", "HEAD")
	tip0 = strings.TrimSpace(tip0)
	writeFile(t, filepath.Join(work, "g"), "b\n")
	runGitWork(t, dir, work, "add", "g")
	runGitWork(t, dir, work, "commit", "-m", "2")
	tip1, _ := runGitOut(t, dir, "rev-parse", "HEAD")
	tip1 = strings.TrimSpace(tip1)

	pack, idx, ok, err := git.PackObjects(dir, []string{tip1}, []string{tip0}, nil)
	if err != nil || !ok {
		t.Fatalf("pack: ok=%v err=%v", ok, err)
	}
	defer os.RemoveAll(filepath.Dir(pack))
	if _, err := os.Stat(idx); err != nil {
		t.Fatal(err)
	}
}

func TestPackObjectsIncrementalSmallerThanFull(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not installed")
	}
	dir := t.TempDir()
	work := filepath.Join(dir, "wt")
	if err := os.MkdirAll(work, 0o755); err != nil {
		t.Fatal(err)
	}
	runGitDir(t, dir, "init", "--bare")
	runGitWork(t, dir, work, "config", "user.email", "t@t.com")
	runGitWork(t, dir, work, "config", "user.name", "t")
	for i := 0; i < 20; i++ {
		writeFile(t, filepath.Join(work, fmt.Sprintf("f%d", i)), fmt.Sprintf("payload-%d\n", i))
		runGitWork(t, dir, work, "add", fmt.Sprintf("f%d", i))
		runGitWork(t, dir, work, "commit", "-m", fmt.Sprintf("c%d", i))
	}
	tip0, _ := runGitOut(t, dir, "rev-parse", "HEAD~19")
	tip0 = strings.TrimSpace(tip0)
	tipN, _ := runGitOut(t, dir, "rev-parse", "HEAD")
	tipN = strings.TrimSpace(tipN)

	fullObjs, _ := runGitOut(t, dir, "rev-list", tipN, "--objects", "--no-object-names")
	incObjs, _ := runGitOut(t, dir, "rev-list", tipN, "^"+tip0, "--objects", "--no-object-names")
	if strings.TrimSpace(incObjs) == strings.TrimSpace(fullObjs) {
		t.Fatalf("rev-list should differ: full lines=%d inc lines=%d",
			len(strings.Split(strings.TrimSpace(fullObjs), "\n")),
			len(strings.Split(strings.TrimSpace(incObjs), "\n")))
	}

	full, _, ok, err := git.PackObjects(dir, []string{tipN}, nil, nil)
	if err != nil || !ok {
		t.Fatalf("full pack: ok=%v err=%v", ok, err)
	}
	defer os.RemoveAll(filepath.Dir(full))
	inc, _, ok, err := git.PackObjects(dir, []string{tipN}, []string{tip0}, nil)
	if err != nil || !ok {
		t.Fatalf("incremental pack: ok=%v err=%v", ok, err)
	}
	defer os.RemoveAll(filepath.Dir(inc))

	fullSize, _ := fileSize(full)
	incSize, _ := fileSize(inc)
	if incSize >= fullSize {
		t.Fatalf("incremental pack should be smaller than full: inc=%d full=%d", incSize, fullSize)
	}
}

func fileSize(path string) (int64, error) {
	st, err := os.Stat(path)
	if err != nil {
		return 0, err
	}
	return st.Size(), nil
}

func runGitDir(t *testing.T, dir string, args ...string) {
	t.Helper()
	cmd := exec.Command("git", append([]string{"--git-dir", dir}, args...)...)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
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

func writeFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}
