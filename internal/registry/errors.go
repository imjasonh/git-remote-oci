package registry

import (
	"errors"
	"net/http"

	"github.com/google/go-containerregistry/pkg/v1/remote/transport"
)

// ErrManifestNotFound indicates the OCI tag has no manifest yet.
var ErrManifestNotFound = errors.New("manifest not found")

// IsManifestNotFound reports whether err is a missing manifest/tag on the registry.
func IsManifestNotFound(err error) bool {
	if errors.Is(err, ErrManifestNotFound) {
		return true
	}
	var terr *transport.Error
	if errors.As(err, &terr) {
		return terr.StatusCode == http.StatusNotFound
	}
	return false
}
