package remote_test

import (
	"testing"

	"github.com/git-remote-oci/git-remote-oci/internal/remote"
)

func TestParseSquashTarget(t *testing.T) {
	t.Setenv("GIT_REMOTE_OCI_TAG", "")

	url, tag, err := remote.ParseSquashTarget("ttl.sh/git:git")
	if err != nil {
		t.Fatal(err)
	}
	if url != "oci://ttl.sh/git" {
		t.Fatalf("url: %q", url)
	}
	if tag != "git" {
		t.Fatalf("tag: %q", tag)
	}

	url, tag, err = remote.ParseSquashTarget("oci::registry.example.com/org/app:main")
	if err != nil {
		t.Fatal(err)
	}
	if url != "oci://registry.example.com/org/app" {
		t.Fatalf("url: %q", url)
	}
	if tag != "main" {
		t.Fatalf("tag: %q", tag)
	}

	url, tag, err = remote.ParseSquashTarget("127.0.0.1:5000/org/repo:git")
	if err != nil {
		t.Fatal(err)
	}
	if url != "oci://127.0.0.1:5000/org/repo" || tag != "git" {
		t.Fatalf("got %q tag %q", url, tag)
	}
}
