package remote

import (
	"fmt"
	"os"
	"strings"

	"github.com/git-remote-oci/git-remote-oci/internal/registry"
	"github.com/google/go-containerregistry/pkg/name"
)

const defaultManifestTag = "git"

// ParseURL converts an oci:: remote URL into a registry repository.
func ParseURL(raw string) (name.Repository, error) {
	s := strings.TrimSpace(raw)
	s = strings.TrimPrefix(s, "oci::")
	s = strings.TrimPrefix(s, "oci:")
	s = strings.TrimPrefix(s, "//")
	if s == "" {
		return name.Repository{}, fmt.Errorf("empty remote URL")
	}
	return registry.ParseRepository(s)
}

// ManifestTag returns the OCI manifest tag for this repository.
func ManifestTag() string {
	if t := os.Getenv("GIT_REMOTE_OCI_TAG"); t != "" {
		return t
	}
	return defaultManifestTag
}
