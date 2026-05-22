package remote

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"strings"
)

// SquashCLI squashes the OCI pack timeline for a remote.
// Usage: git-remote-oci squash <remote|oci::url|host/repo[:tag]>
func SquashCLI(args []string) error {
	if len(args) == 0 {
		return fmt.Errorf("usage: git-remote-oci squash <remote|oci::url|host/repo[:tag]>")
	}
	url, tag, err := ParseSquashTarget(args[0])
	if err != nil {
		return err
	}
	h, err := NewHelper(url)
	if err != nil {
		return err
	}
	h.Tag = tag
	h.ProgressEnabled = true
	res, err := h.Squash(context.Background())
	if err != nil {
		return err
	}
	if res.Skipped {
		fmt.Fprintf(os.Stderr, "squash: skipped (%d pack pairs)\n", res.PairsBefore)
		return nil
	}
	fmt.Fprintf(os.Stderr, "squash: %d pack pairs → %d\n", res.PairsBefore, res.PairsAfter)
	return nil
}

func gitRemoteURL(name string) (string, error) {
	cmd := exec.Command("git", "config", "--get", "remote."+name+".url")
	out, err := cmd.Output()
	if err != nil {
		return "", fmt.Errorf("read remote.%s.url: %w", name, err)
	}
	url := strings.TrimSpace(string(out))
	if url == "" {
		return "", fmt.Errorf("remote %q has no url", name)
	}
	return url, nil
}
