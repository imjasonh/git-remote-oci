package remote_test

import (
	"testing"

	"github.com/git-remote-oci/git-remote-oci/internal/remote"
)

func TestParsePushLine(t *testing.T) {
	spec, err := remote.ParsePushLine("push refs/heads/main:refs/heads/main")
	if err != nil || spec.Src != "refs/heads/main" || spec.Dst != "refs/heads/main" || spec.Force {
		t.Fatalf("got %+v err=%v", spec, err)
	}
	spec, err = remote.ParsePushLine("push +abc:refs/heads/x")
	if err != nil || !spec.Force || spec.Src != "abc" {
		t.Fatalf("got %+v err=%v", spec, err)
	}
}

func TestParseURL(t *testing.T) {
	repo, err := remote.ParseURL("oci::registry.example.com/org/app")
	if err != nil {
		t.Fatal(err)
	}
	if repo.Name() != "registry.example.com/org/app" {
		t.Fatalf("got %q", repo.Name())
	}
}
