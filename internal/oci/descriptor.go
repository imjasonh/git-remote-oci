package oci

import "github.com/opencontainers/go-digest"

// Descriptor is an OCI content descriptor (blob or config reference).
type Descriptor struct {
	MediaType   string            `json:"mediaType"`
	Digest      digest.Digest     `json:"digest"`
	Size        int64             `json:"size"`
	Annotations map[string]string `json:"annotations,omitempty"`
}
