package progress

import (
	"bytes"
	"strings"
	"testing"
)

func TestReporterPlainPhase(t *testing.T) {
	var buf bytes.Buffer
	r := New(&buf, Config{Fancy: false})
	r.Phase("upload pack")
	if !strings.Contains(buf.String(), "upload pack") {
		t.Fatalf("got %q", buf.String())
	}
}

func TestParallelBarsPlainFinish(t *testing.T) {
	var buf bytes.Buffer
	r := New(&buf, Config{Fancy: false})
	bars := NewParallelBars(r)
	bars.Register("a", "layer 1/2 packfile", 100)
	bars.Finish("a")
	if !strings.Contains(buf.String(), "layer 1/2 packfile done") {
		t.Fatalf("got %q", buf.String())
	}
}

func TestCountingReader(t *testing.T) {
	var buf bytes.Buffer
	r := New(&buf, Config{Fancy: false})
	data := bytes.NewReader([]byte("hello world"))
	cr := CountingReader(data, 11, r, "pack")
	_, _ = cr.Read(make([]byte, 20))
	r.ByteFinish("pack")
	if !strings.Contains(buf.String(), "pack") {
		t.Fatalf("got %q", buf.String())
	}
}
