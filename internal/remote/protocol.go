package remote

import (
	"fmt"
	"strings"
)

// PushSpec is one ref update from a "push" command line.
type PushSpec struct {
	Src   string
	Dst   string
	Force bool
}

// ParsePushLine parses "push [+]<src>:<dst>".
func ParsePushLine(line string) (PushSpec, error) {
	line = strings.TrimSpace(line)
	if !strings.HasPrefix(line, "push ") {
		return PushSpec{}, fmt.Errorf("not a push line: %q", line)
	}
	rest := strings.TrimSpace(line[5:])
	force := strings.HasPrefix(rest, "+")
	if force {
		rest = rest[1:]
	}
	before, dst, ok := strings.Cut(rest, ":")
	if !ok {
		return PushSpec{}, fmt.Errorf("malformed push: %q", line)
	}
	return PushSpec{Src: before, Dst: dst, Force: force}, nil
}

// ParseFetchLine parses "fetch <oid> <ref>".
func ParseFetchLine(line string) (oid, ref string, err error) {
	line = strings.TrimSpace(line)
	if !strings.HasPrefix(line, "fetch ") {
		return "", "", fmt.Errorf("not a fetch line: %q", line)
	}
	rest := strings.TrimSpace(line[6:])
	oid, ref, ok := strings.Cut(rest, " ")
	if !ok {
		return "", "", fmt.Errorf("malformed fetch: %q", line)
	}
	return oid, ref, nil
}
