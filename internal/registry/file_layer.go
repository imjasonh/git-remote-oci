package registry

import (
	"io"
	"os"

	v1 "github.com/google/go-containerregistry/pkg/v1"
	"github.com/google/go-containerregistry/pkg/v1/types"
)

// fileLayer is a v1.Layer that streams raw file bytes (no gzip) for registry upload.
type fileLayer struct {
	path      string
	mediaType types.MediaType
	digest    v1.Hash
	size      int64
}

// newFileLayer opens path once to compute digest/size, then streams on upload.
func newFileLayer(path string, mediaType types.MediaType) (*fileLayer, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	h, sz, err := v1.SHA256(f)
	if err != nil {
		return nil, err
	}
	return &fileLayer{
		path:      path,
		mediaType: mediaType,
		digest:    h,
		size:      sz,
	}, nil
}

func (l *fileLayer) Digest() (v1.Hash, error)         { return l.digest, nil }
func (l *fileLayer) DiffID() (v1.Hash, error)       { return l.digest, nil }
func (l *fileLayer) Size() (int64, error)             { return l.size, nil }
func (l *fileLayer) MediaType() (types.MediaType, error) { return l.mediaType, nil }

func (l *fileLayer) Compressed() (io.ReadCloser, error) {
	return os.Open(l.path)
}

func (l *fileLayer) Uncompressed() (io.ReadCloser, error) {
	return os.Open(l.path)
}
