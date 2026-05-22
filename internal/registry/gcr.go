package registry

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net/http"
	"strings"

	"github.com/git-remote-oci/git-remote-oci/internal/oci"
	"github.com/google/go-containerregistry/pkg/name"
	v1 "github.com/google/go-containerregistry/pkg/v1"
	"github.com/google/go-containerregistry/pkg/v1/partial"
	"github.com/google/go-containerregistry/pkg/v1/remote"
	"github.com/google/go-containerregistry/pkg/v1/static"
	"github.com/google/go-containerregistry/pkg/v1/types"
	"github.com/opencontainers/go-digest"
)

type ctxKeyIfMatch struct{}

// WithIfMatch attaches an OCI If-Match header value to manifest PUT requests.
func WithIfMatch(ctx context.Context, d digest.Digest) context.Context {
	if d == "" {
		return ctx
	}
	return context.WithValue(ctx, ctxKeyIfMatch{}, d.String())
}

// GCRClient implements Client using github.com/google/go-containerregistry/pkg/v1/remote.
type GCRClient struct {
	Repo    name.Repository
	Options []remote.Option
}

// NewGCRClient returns a Client that uses go-containerregistry for registry I/O.
// Pass remote.WithAuth or remote.WithAuthFromKeychain in opts; when omitted, requests are anonymous.
func NewGCRClient(repo name.Repository, opts ...remote.Option) *GCRClient {
	base := []remote.Option{
		remote.WithTransport(sharedTransport()),
	}
	return &GCRClient{Repo: repo, Options: append(base, opts...)}
}

// ParseRepository parses a repository string (e.g. registry.example.com/org/app).
func ParseRepository(repo string) (name.Repository, error) {
	r, err := name.NewRepository(repo)
	if err == nil {
		return r, nil
	}
	return name.NewRepository(repo, name.Insecure)
}

// GetManifest implements Client.
func (c *GCRClient) GetManifest(ctx context.Context, tag string) ([]byte, digest.Digest, error) {
	ref := c.Repo.Tag(tag)
	desc, err := remote.Get(ref, append(c.Options, remote.WithContext(ctx))...)
	if err != nil {
		if IsManifestNotFound(err) {
			return nil, "", ErrManifestNotFound
		}
		return nil, "", fmt.Errorf("remote.Get: %w", err)
	}
	return desc.Manifest, digest.Digest(desc.Digest.String()), nil
}

// GetBlob implements Client.
func (c *GCRClient) GetBlob(ctx context.Context, d digest.Digest) (io.ReadCloser, error) {
	ref := c.Repo.Digest(d.String())
	layer, err := remote.Layer(ref, append(c.Options, remote.WithContext(ctx))...)
	if err != nil {
		return nil, fmt.Errorf("remote.Layer: %w", err)
	}
	return layer.Compressed()
}

// BlobExists implements Client.
func (c *GCRClient) BlobExists(ctx context.Context, d digest.Digest) (bool, error) {
	ref := c.Repo.Digest(d.String())
	_, err := remote.Head(ref, append(c.Options, remote.WithContext(ctx))...)
	if err != nil {
		if IsManifestNotFound(err) || isBlobNotFound(err) {
			return false, nil
		}
		return false, err
	}
	return true, nil
}

func isBlobNotFound(err error) bool {
	if err == nil {
		return false
	}
	s := err.Error()
	return strings.Contains(s, "404") || strings.Contains(s, "BLOB_UNKNOWN") || strings.Contains(s, "NAME_UNKNOWN")
}

// Upload implements Client (intended for small blobs such as config JSON).
func (c *GCRClient) Upload(ctx context.Context, mediaType string, content io.Reader, size int64) (oci.Descriptor, error) {
	_ = size
	data, err := io.ReadAll(content)
	if err != nil {
		return oci.Descriptor{}, err
	}
	layer := static.NewLayer(data, types.MediaType(mediaType))
	return c.writeLayer(ctx, layer)
}

// UploadFile implements Client.
func (c *GCRClient) UploadFile(ctx context.Context, mediaType, path string) (oci.Descriptor, error) {
	layer, err := newFileLayer(path, types.MediaType(mediaType))
	if err != nil {
		return oci.Descriptor{}, err
	}
	return c.writeLayer(ctx, layer)
}

func (c *GCRClient) writeLayer(ctx context.Context, layer v1.Layer) (oci.Descriptor, error) {
	h, err := layer.Digest()
	if err != nil {
		return oci.Descriptor{}, err
	}
	exists, err := c.BlobExists(ctx, digest.Digest(h.String()))
	if err != nil {
		return oci.Descriptor{}, err
	}
	if !exists {
		if err := remote.WriteLayer(c.Repo, layer, append(c.Options, remote.WithContext(ctx))...); err != nil {
			return oci.Descriptor{}, fmt.Errorf("remote.WriteLayer: %w", err)
		}
	}
	return layerToOCI(layer)
}

// PutManifest implements Client.
func (c *GCRClient) PutManifest(ctx context.Context, tag string, raw []byte, ifMatch digest.Digest) (digest.Digest, error) {
	ref := c.Repo.Tag(tag)
	ctx = WithIfMatch(ctx, ifMatch)
	t := &rawTaggable{raw: raw, mediaType: oci.MediaTypeManifest}
	if err := remote.Put(ref, t, append(c.Options, remote.WithContext(ctx))...); err != nil {
		return "", fmt.Errorf("remote.Put: %w", err)
	}
	h, _, err := v1.SHA256(bytes.NewReader(raw))
	if err != nil {
		return "", err
	}
	return digest.Digest(h.String()), nil
}

func layerToOCI(layer v1.Layer) (oci.Descriptor, error) {
	desc, err := partial.Descriptor(layer)
	if err != nil {
		return oci.Descriptor{}, err
	}
	ann := make(map[string]string, len(desc.Annotations))
	for k, v := range desc.Annotations {
		ann[k] = v
	}
	return oci.Descriptor{
		MediaType:   string(desc.MediaType),
		Digest:      digest.Digest(desc.Digest.String()),
		Size:        desc.Size,
		Annotations: ann,
	}, nil
}

type rawTaggable struct {
	raw       []byte
	mediaType string
}

func (t *rawTaggable) RawManifest() ([]byte, error) { return t.raw, nil }

func (t *rawTaggable) MediaType() (types.MediaType, error) {
	return types.MediaType(t.mediaType), nil
}

type ifMatchTransport struct {
	base http.RoundTripper
}

func (t *ifMatchTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	base := t.base
	if base == nil {
		base = http.DefaultTransport
	}
	if v := req.Context().Value(ctxKeyIfMatch{}); v != nil {
		if s, ok := v.(string); ok && s != "" &&
			req.Method == http.MethodPut &&
			strings.Contains(req.URL.Path, "/manifests/") {
			req = req.Clone(req.Context())
			req.Header.Set("If-Match", s)
		}
	}
	return base.RoundTrip(req)
}
