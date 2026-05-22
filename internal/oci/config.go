package oci

import (
	"encoding/json"
	"fmt"
)

// RepoConfig is the config blob payload: the refs database for one manifest tag.
type RepoConfig struct {
	RepoVersion int               `json:"repoVersion"`
	Refs        map[string]string `json:"refs"`
	Head        string            `json:"head"`
}

// NewRepoConfig returns an empty v1 config with the given default HEAD symref.
func NewRepoConfig(headSymref string) *RepoConfig {
	return &RepoConfig{
		RepoVersion: 1,
		Refs:        make(map[string]string),
		Head:        headSymref,
	}
}

// RefCommit returns the object id for a fully-qualified ref, or "" if missing.
func (c *RepoConfig) RefCommit(ref string) string {
	if c == nil || c.Refs == nil {
		return ""
	}
	return c.Refs[ref]
}

// SetRef updates or inserts a ref → commit mapping. An empty commit deletes the ref.
func (c *RepoConfig) SetRef(ref, commit string) {
	if c.Refs == nil {
		c.Refs = make(map[string]string)
	}
	if commit == "" {
		delete(c.Refs, ref)
		return
	}
	c.Refs[ref] = commit
}

// Marshal serializes the config for upload as a config blob.
func (c *RepoConfig) Marshal() ([]byte, error) {
	b, err := json.Marshal(c)
	if err != nil {
		return nil, fmt.Errorf("marshal repo config: %w", err)
	}
	return b, nil
}

// ParseRepoConfig decodes a downloaded config blob.
func ParseRepoConfig(data []byte) (*RepoConfig, error) {
	var cfg RepoConfig
	if err := json.Unmarshal(data, &cfg); err != nil {
		return nil, fmt.Errorf("parse repo config: %w", err)
	}
	if cfg.RepoVersion != 1 {
		return nil, fmt.Errorf("unsupported repoVersion %d", cfg.RepoVersion)
	}
	return &cfg, nil
}
