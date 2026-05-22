// Package registry abstracts OCI Distribution API operations via go-containerregistry.
package registry

import (
	"context"
	"io"

	"github.com/git-remote-oci/git-remote-oci/internal/oci"
	"github.com/opencontainers/go-digest"
)

// Client performs blob and manifest I/O against an OCI registry repository.
type Client interface {
	// GetManifest returns the manifest JSON and its digest (for If-Match on push).
	GetManifest(ctx context.Context, tag string) (raw []byte, manifestDigest digest.Digest, err error)

	// GetBlob downloads a content-addressable blob by digest.
	GetBlob(ctx context.Context, d digest.Digest) (io.ReadCloser, error)

	// Upload pushes a blob from an io.Reader (small payloads; may buffer).
	Upload(ctx context.Context, mediaType string, content io.Reader, size int64) (oci.Descriptor, error)

	// UploadFile streams a blob from disk without loading it entirely into memory.
	UploadFile(ctx context.Context, mediaType, path string) (oci.Descriptor, error)

	// BlobExists reports whether digest is already present in the repository.
	BlobExists(ctx context.Context, d digest.Digest) (bool, error)

	// PutManifest atomically replaces the tag, requiring If-Match when prior digest is set.
	PutManifest(ctx context.Context, tag string, raw []byte, ifMatch digest.Digest) (digest.Digest, error)
}
