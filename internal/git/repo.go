package git

import (
	"encoding/hex"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

// InitBare creates a new bare repository at dir.
func InitBare(dir string) error {
	cmd := exec.Command("git", "init", "--bare", dir)
	var stderr strings.Builder
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("git init --bare: %w: %s", err, stderr.String())
	}
	return nil
}

// ImportPackPair installs a .pack/.idx pair into a repository's object store.
// fixThin should be true when the pack may contain thin deltas against objects already in dir.
func ImportPackPair(dir, packPath, idxPath string, fixThin bool) error {
	if fixThin {
		f, err := os.Open(packPath)
		if err != nil {
			return err
		}
		defer f.Close()
		cmd := exec.Command("git", "--git-dir", dir, "index-pack", "--stdin", "--fix-thin")
		cmd.Stdin = f
		var stderr strings.Builder
		cmd.Stderr = &stderr
		if err := cmd.Run(); err != nil {
			return fmt.Errorf("index-pack --stdin --fix-thin: %w: %s", err, stderr.String())
		}
		return nil
	}
	return installPackPair(dir, packPath, idxPath)
}

func installPackPair(dir, packPath, idxPath string) error {
	if idxPath == "" {
		return fmt.Errorf("install pack pair: missing idx for %s", packPath)
	}
	id, err := packIDFromFile(packPath)
	if err != nil {
		return err
	}
	destDir := filepath.Join(dir, "objects", "pack")
	if err := os.MkdirAll(destDir, 0o755); err != nil {
		return err
	}
	destPack := filepath.Join(destDir, "pack-"+id+".pack")
	destIdx := filepath.Join(destDir, "pack-"+id+".idx")
	if err := copyFile(packPath, destPack); err != nil {
		return err
	}
	return copyFile(idxPath, destIdx)
}

func packIDFromFile(packPath string) (string, error) {
	f, err := os.Open(packPath)
	if err != nil {
		return "", err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return "", err
	}
	if st.Size() < 20 {
		return "", fmt.Errorf("pack file too small: %s", packPath)
	}
	trailer := make([]byte, 20)
	if _, err := f.ReadAt(trailer, st.Size()-20); err != nil {
		return "", err
	}
	return hex.EncodeToString(trailer), nil
}

func copyFile(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o644)
	if err != nil {
		return err
	}
	defer out.Close()
	if _, err := io.Copy(out, in); err != nil {
		return err
	}
	return out.Close()
}

// UpdateRef sets a ref in a bare repository.
func UpdateRef(dir, ref, oid string) error {
	_, err := runIn(dir, "update-ref", ref, oid)
	return err
}

// SymbolicRef sets HEAD to point at the given symref target.
func SymbolicRef(dir, target string) error {
	_, err := runIn(dir, "symbolic-ref", "HEAD", target)
	return err
}

// ObjectExists reports whether oid is present in the repository object database.
func ObjectExists(dir, oid string) (bool, error) {
	_, err := runIn(dir, "cat-file", "-t", oid)
	if err != nil {
		return false, nil
	}
	return true, nil
}

// ShallowBoundaryAtDepth returns the oldest commit in the first `depth` commits along tip's ancestry.
func ShallowBoundaryAtDepth(dir, tip string, depth int) (string, error) {
	if depth <= 0 {
		return "", fmt.Errorf("shallow boundary: depth must be positive")
	}
	current := tip
	for i := 0; i < depth-1; i++ {
		parent, err := runIn(dir, "rev-parse", current+"^")
		if err != nil {
			return current, nil
		}
		current = strings.TrimSpace(parent)
	}
	return current, nil
}

// ShallowBoundary walks up to depth commits from tip using only objects present in dir.
// needShallow is true when the oldest commit in that window has no parent in dir.
func ShallowBoundary(dir, tip string, depth int) (boundary string, needShallow bool, err error) {
	if depth <= 0 {
		return "", false, fmt.Errorf("shallow boundary: depth must be positive")
	}
	current := tip
	for i := 0; i < depth-1; i++ {
		parent, err := runIn(dir, "rev-parse", current+"^")
		if err != nil {
			return current, true, nil
		}
		parent = strings.TrimSpace(parent)
		has, err := ObjectExists(dir, parent)
		if err != nil {
			return "", false, err
		}
		if !has {
			return current, true, nil
		}
		current = parent
	}
	parent, err := runIn(dir, "rev-parse", current+"^")
	if err != nil {
		return current, true, nil
	}
	parent = strings.TrimSpace(parent)
	has, err := ObjectExists(dir, parent)
	if err != nil {
		return "", false, err
	}
	if !has {
		return current, true, nil
	}
	return current, false, nil
}

// RegisterShallow records a shallow boundary commit in the repository's .git/shallow file.
func RegisterShallow(dir, oid string) error {
	path := filepath.Join(dir, "shallow")
	data, err := os.ReadFile(path)
	if err != nil && !os.IsNotExist(err) {
		return err
	}
	if strings.Contains(string(data), oid+"\n") {
		return nil
	}
	f, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
	if err != nil {
		return err
	}
	defer f.Close()
	_, err = fmt.Fprintf(f, "%s\n", oid)
	return err
}

// RepackAll consolidates all packs in dir into one pack under objects/pack.
func RepackAll(dir string) (packPath, idxPath string, err error) {
	if _, err := runIn(dir, "repack", "-a", "-d", "-f"); err != nil {
		return "", "", err
	}
	packDir := filepath.Join(dir, "objects", "pack")
	matches, err := filepath.Glob(filepath.Join(packDir, "*.pack"))
	if err != nil {
		return "", "", err
	}
	var packs []string
	for _, p := range matches {
		if strings.HasSuffix(p, ".keep") {
			continue
		}
		packs = append(packs, p)
	}
	if len(packs) != 1 {
		return "", "", fmt.Errorf("expected 1 pack after repack, found %d in %s", len(packs), packDir)
	}
	packPath = packs[0]
	idxPath = strings.TrimSuffix(packPath, ".pack") + ".idx"
	if _, err := os.Stat(idxPath); err != nil {
		return "", "", fmt.Errorf("missing idx for %s: %w", packPath, err)
	}
	return packPath, idxPath, nil
}
