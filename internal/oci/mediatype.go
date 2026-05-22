// Package oci defines OCI Image Specification v1.1+ artifact types for Git repositories.
package oci

// Custom and standard media types used by git-remote-oci.
// See docs/architecture.md for the full layout.
const (
	MediaTypeManifest = "application/vnd.oci.image.manifest.v1+json"
	ArtifactTypeRepo  = "application/vnd.git.repository.v1+json"

	MediaTypeRepoConfig = "application/vnd.git.repo.config.v1+json"
	MediaTypePackfile   = "application/vnd.git.repo.packfile.v1+raw"
	MediaTypeIndex      = "application/vnd.git.repo.idx.v1+raw"
)

// Well-known annotation keys.
const (
	AnnotationCreated       = "org.opencontainers.image.created"
	AnnotationHelperVersion = "git.remote.helper/version"
	AnnotationIndexDigest   = "git.index.digest"
)
