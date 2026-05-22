// Package git runs local git commands against GIT_DIR.
package git

import (
	"bytes"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/git-remote-oci/git-remote-oci/internal/progress"
)

// Dir returns the repository directory from GIT_DIR.
func Dir() string {
	if d := os.Getenv("GIT_DIR"); d != "" {
		return d
	}
	return "."
}

// RevParse resolves a revision to a full object id.
func RevParse(rev string) (string, error) {
	out, err := run("rev-parse", rev)
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(out), nil
}

// IsAncestor returns true if ancestor is an ancestor of descendant.
func IsAncestor(ancestor, descendant string) (bool, error) {
	err := runQuiet("merge-base", "--is-ancestor", ancestor, descendant)
	if err == nil {
		return true, nil
	}
	if ee, ok := err.(*exec.ExitError); ok && ee.ExitCode() == 1 {
		return false, nil
	}
	return false, err
}

// PackObjects writes a pack and idx for objects reachable from include but not from exclude.
// Returns paths to the .pack and .idx files. If there is nothing to pack, ok is false.
func PackObjects(dir string, include []string, exclude []string, rep *progress.Reporter) (packPath, idxPath string, ok bool, err error) {
	if rep == nil {
		rep = progress.Nop()
	}
	if len(include) == 0 {
		return "", "", false, nil
	}
	// pack-objects --revs expects rev-list-style stdin: exclusions first, then tips.
	var revs []string
	for _, ex := range exclude {
		if ex != "" && !isZeroOID(ex) {
			revs = append(revs, "^"+ex)
		}
	}
	for _, inc := range include {
		revs = append(revs, inc)
	}
	if len(revs) == 0 {
		return "", "", false, nil
	}
	objects := strings.Join(revs, "\n") + "\n"

	tmp, err := os.MkdirTemp("", "git-remote-oci-pack-")
	if err != nil {
		return "", "", false, err
	}
	packPath = filepath.Join(tmp, "pack.pack")

	rep.StartSpinner("git pack-objects")
	// Do not use --thin: bases for excluded history live in prior OCI pack layers, not
	// necessarily in the local object db used to build the idx before upload.
	packBytes, err := runPackObjects(dir, objects, false)
	rep.StopSpinner()
	if err != nil {
		os.RemoveAll(tmp)
		return "", "", false, err
	}
	if len(packBytes) == 0 {
		os.RemoveAll(tmp)
		return "", "", false, nil
	}
	if err := os.WriteFile(packPath, packBytes, 0o644); err != nil {
		os.RemoveAll(tmp)
		return "", "", false, err
	}

	rep.StartSpinner("index-pack")
	packPath, idxPath, err = indexPackForUpload(dir, tmp, packPath)
	rep.StopSpinner()
	if err != nil {
		os.RemoveAll(tmp)
		return "", "", false, err
	}
	rep.Detail(fmt.Sprintf("pack %s", progress.FileSizeLabel(packPath)))
	return packPath, idxPath, true, nil
}

func runPackObjects(dir, revListStdin string, thin bool) ([]byte, error) {
	args := []string{"pack-objects", "--revs", "--stdout"}
	if thin {
		args = append(args, "--thin")
	}
	cmd := exec.Command("git", append([]string{"--git-dir", dir}, args...)...)
	cmd.Stdin = strings.NewReader(revListStdin)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		return nil, fmt.Errorf("pack-objects: %w: %s", err, stderr.String())
	}
	return stdout.Bytes(), nil
}

// indexPackForUpload writes a .idx beside packPath without altering pack bytes.
func indexPackForUpload(sourceDir, tmpDir, packPath string) (packPathOut, idxPath string, err error) {
	idxPath = filepath.Join(tmpDir, "pack.idx")
	cmd := exec.Command("git", "--git-dir", sourceDir, "index-pack", "-o", idxPath, packPath)
	var stderr strings.Builder
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		msg := stderr.String() + err.Error()
		if strings.Contains(msg, "unresolved delta") {
			if packOut, idxOut, thinErr := indexPackThinIdx(sourceDir, tmpDir, packPath); thinErr == nil {
				return packOut, idxOut, nil
			}
		}
		return "", "", fmt.Errorf("index-pack -o: %w: %s", err, stderr.String())
	}
	if _, err := os.Stat(idxPath); err != nil {
		return "", "", fmt.Errorf("index-pack -o: missing %s: %w", idxPath, err)
	}
	return packPath, idxPath, nil
}

// indexPackThinIdx builds a matching pack/idx using --fix-thin (pack is thickened for upload).
func indexPackThinIdx(sourceDir, tmpDir, packPath string) (packPathOut, idxPath string, err error) {
	packDir := filepath.Join(sourceDir, "objects", "pack")
	before, err := filepath.Glob(filepath.Join(packDir, "pack-*.idx"))
	if err != nil {
		return "", "", err
	}
	beforeSet := make(map[string]struct{}, len(before))
	for _, p := range before {
		beforeSet[p] = struct{}{}
	}

	f, err := os.Open(packPath)
	if err != nil {
		return "", "", err
	}
	defer f.Close()
	cmd := exec.Command("git", "--git-dir", sourceDir, "index-pack", "--stdin", "--fix-thin")
	cmd.Stdin = f
	var stderr strings.Builder
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		return "", "", fmt.Errorf("index-pack --stdin --fix-thin: %w: %s", err, stderr.String())
	}

	after, err := filepath.Glob(filepath.Join(packDir, "pack-*.idx"))
	if err != nil {
		return "", "", err
	}
	var newIdx string
	for _, p := range after {
		if _, ok := beforeSet[p]; !ok {
			newIdx = p
			break
		}
	}
	if newIdx == "" {
		return "", "", fmt.Errorf("index-pack --fix-thin: no new idx in %s", packDir)
	}
	newPack := strings.TrimSuffix(newIdx, ".idx") + ".pack"
	outIdx := filepath.Join(tmpDir, "pack.idx")
	if err := copyFile(newIdx, outIdx); err != nil {
		return "", "", err
	}
	if err := copyFile(newPack, packPath); err != nil {
		return "", "", err
	}
	_ = os.Remove(newIdx)
	_ = os.Remove(newPack)
	return packPath, outIdx, nil
}

// resolveIndexedPackPair returns the pack-<hash> pair produced by index-pack.
func resolveIndexedPackPair(dir string) (packPath, idxPath string, err error) {
	idxMatches, err := filepath.Glob(filepath.Join(dir, "pack-*.idx"))
	if err != nil {
		return "", "", err
	}
	if len(idxMatches) == 1 {
		idxPath = idxMatches[0]
		packPath = strings.TrimSuffix(idxPath, ".idx") + ".pack"
		if _, err := os.Stat(packPath); err != nil {
			return "", "", fmt.Errorf("missing pack for %s: %w", idxPath, err)
		}
		_ = os.Remove(filepath.Join(dir, "pack.pack"))
		return packPath, idxPath, nil
	}
	packPath = filepath.Join(dir, "pack.pack")
	idxPath = filepath.Join(dir, "pack.idx")
	if _, err := os.Stat(packPath); err != nil {
		return "", "", fmt.Errorf("index-pack: no pack pair in %s", dir)
	}
	if _, err := os.Stat(idxPath); err != nil {
		return "", "", fmt.Errorf("index-pack: missing idx beside %s", packPath)
	}
	return packPath, idxPath, nil
}

func isZeroOID(s string) bool {
	s = strings.TrimSpace(s)
	if s == "" {
		return true
	}
	for _, c := range s {
		if c != '0' {
			return false
		}
	}
	return true
}

func run(args ...string) (string, error) {
	return runIn(Dir(), args...)
}

func runIn(dir string, args ...string) (string, error) {
	cmd := exec.Command("git", append([]string{"--git-dir", dir}, args...)...)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		return "", fmt.Errorf("git %s: %w: %s", strings.Join(args, " "), err, strings.TrimSpace(stderr.String()))
	}
	return stdout.String(), nil
}

func runQuiet(args ...string) error {
	cmd := exec.Command("git", append([]string{"--git-dir", Dir()}, args...)...)
	cmd.Stdout = nil
	cmd.Stderr = nil
	return cmd.Run()
}
