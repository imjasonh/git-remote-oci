package remote

import (
	"fmt"
	"strings"
)

// ParseSquashTarget resolves a squash CLI argument to an oci:: URL and manifest tag.
//
// Accepted forms:
//   - git remote name (no slash): origin
//   - full URL: oci::ttl.sh/org/repo
//   - registry shorthand: ttl.sh/org/repo or ttl.sh/org/repo:tag
func ParseSquashTarget(target string) (url, tag string, err error) {
	target = strings.TrimSpace(target)
	if target == "" {
		return "", "", fmt.Errorf("empty target")
	}

	tag = ManifestTag()

	if strings.HasPrefix(target, "oci:") {
		repo, tagSuffix := splitRepoPathAndTag(strings.TrimPrefix(strings.TrimPrefix(target, "oci::"), "oci:"))
		if tagSuffix != "" {
			tag = tagSuffix
		}
		return "oci://" + repo, tag, nil
	}

	// Simple names are git remotes (origin, tmp, …).
	if !strings.Contains(target, "/") {
		url, err := gitRemoteURL(target)
		if err != nil {
			return "", "", err
		}
		return url, tag, nil
	}

	// host/path or host:port/path[:tag]
	repo, tagSuffix := splitRepoPathAndTag(target)
	if tagSuffix != "" {
		tag = tagSuffix
	}
	return "oci://" + repo, tag, nil
}

// splitRepoPathAndTag splits "registry.example.com/org/app:main" into repo and tag.
// A colon only starts a tag suffix after the first slash (repo path), so
// "127.0.0.1:5000/org/app:git" keeps the registry port intact.
func splitRepoPathAndTag(s string) (repo, tag string) {
	slash := strings.Index(s, "/")
	if slash < 0 {
		return s, ""
	}
	lastColon := strings.LastIndex(s, ":")
	if lastColon <= slash {
		return s, ""
	}
	return s[:lastColon], s[lastColon+1:]
}
