package oci

import (
	"encoding/json"
	"fmt"

	"github.com/opencontainers/go-digest"
)

// Manifest is the state snapshot for a single OCI tag (e.g. main).
// layers[0] is base history; each push appends pack+idx pairs at the end.
type Manifest struct {
	SchemaVersion int               `json:"schemaVersion"`
	MediaType     string            `json:"mediaType"`
	ArtifactType  string            `json:"artifactType"`
	Config        Descriptor        `json:"config"`
	Layers        []Descriptor      `json:"layers"`
	Annotations   map[string]string `json:"annotations,omitempty"`
}

// NewManifest builds an empty repository manifest for a new tag.
func NewManifest() *Manifest {
	return &Manifest{
		SchemaVersion: 2,
		MediaType:     MediaTypeManifest,
		ArtifactType:  ArtifactTypeRepo,
		Layers:        nil,
		Annotations:   make(map[string]string),
	}
}

// PackIndexPair associates one packfile layer with its index layer in the timeline.
type PackIndexPair struct {
	Pack Descriptor
	Idx  Descriptor
}

// Timeline returns pack/index pairs in manifest order (oldest → newest).
// Pack layers carry AnnotationIndexDigest pointing at the following idx blob.
func (m *Manifest) Timeline() ([]PackIndexPair, error) {
	if m == nil {
		return nil, nil
	}
	var pairs []PackIndexPair
	idxByDigest := make(map[digest.Digest]Descriptor)
	for _, layer := range m.Layers {
		if layer.MediaType == MediaTypeIndex {
			idxByDigest[layer.Digest] = layer
		}
	}
	for _, layer := range m.Layers {
		if layer.MediaType != MediaTypePackfile {
			continue
		}
		idxDigestStr, ok := layer.Annotations[AnnotationIndexDigest]
		if !ok {
			return nil, fmt.Errorf("pack layer %s missing %s annotation", layer.Digest, AnnotationIndexDigest)
		}
		idxDigest, err := digest.Parse(idxDigestStr)
		if err != nil {
			return nil, fmt.Errorf("invalid index digest annotation on %s: %w", layer.Digest, err)
		}
		idx, ok := idxByDigest[idxDigest]
		if !ok {
			return nil, fmt.Errorf("pack %s references missing index %s", layer.Digest, idxDigest)
		}
		pairs = append(pairs, PackIndexPair{Pack: layer, Idx: idx})
	}
	return pairs, nil
}

// AppendPackPair appends a new packfile and its index to the timeline (Phase 4).
func (m *Manifest) AppendPackPair(pack, idx Descriptor) error {
	if pack.MediaType != MediaTypePackfile {
		return fmt.Errorf("expected pack media type %s, got %s", MediaTypePackfile, pack.MediaType)
	}
	if idx.MediaType != MediaTypeIndex {
		return fmt.Errorf("expected index media type %s, got %s", MediaTypeIndex, idx.MediaType)
	}
	if pack.Annotations == nil {
		pack.Annotations = make(map[string]string)
	}
	pack.Annotations[AnnotationIndexDigest] = idx.Digest.String()
	m.Layers = append(m.Layers, pack, idx)
	return nil
}

// SetTimeline replaces all pack layers with a single pack/index pair (squash).
func (m *Manifest) SetTimeline(pack, idx Descriptor) error {
	if pack.MediaType != MediaTypePackfile {
		return fmt.Errorf("expected pack media type %s, got %s", MediaTypePackfile, pack.MediaType)
	}
	if idx.MediaType != MediaTypeIndex {
		return fmt.Errorf("expected index media type %s, got %s", MediaTypeIndex, idx.MediaType)
	}
	if pack.Annotations == nil {
		pack.Annotations = make(map[string]string)
	}
	pack.Annotations[AnnotationIndexDigest] = idx.Digest.String()
	m.Layers = []Descriptor{pack, idx}
	return nil
}

// TailPair returns the newest pack/index pair (for shallow fetch).
func (m *Manifest) TailPair() (PackIndexPair, bool, error) {
	pairs, err := m.Timeline()
	if err != nil || len(pairs) == 0 {
		return PackIndexPair{}, false, err
	}
	return pairs[len(pairs)-1], true, nil
}

// Marshal serializes the manifest for PUT with If-Match.
func (m *Manifest) Marshal() ([]byte, error) {
	b, err := json.Marshal(m)
	if err != nil {
		return nil, fmt.Errorf("marshal manifest: %w", err)
	}
	return b, nil
}

// ParseManifest decodes a registry GET response.
func ParseManifest(data []byte) (*Manifest, error) {
	var man Manifest
	if err := json.Unmarshal(data, &man); err != nil {
		return nil, fmt.Errorf("parse manifest: %w", err)
	}
	if man.SchemaVersion != 2 {
		return nil, fmt.Errorf("unsupported schemaVersion %d", man.SchemaVersion)
	}
	if man.ArtifactType != ArtifactTypeRepo {
		return nil, fmt.Errorf("unexpected artifactType %q", man.ArtifactType)
	}
	return &man, nil
}
