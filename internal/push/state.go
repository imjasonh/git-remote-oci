package push

import (
	"github.com/git-remote-oci/git-remote-oci/internal/oci"
	"github.com/opencontainers/go-digest"
)

// RemoteState holds manifest and config already read from the registry.
type RemoteState struct {
	Manifest       *oci.Manifest
	Config         *oci.RepoConfig
	ManifestDigest digest.Digest
}
