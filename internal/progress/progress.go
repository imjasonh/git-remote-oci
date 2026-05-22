// Package progress reports rich status to stderr for git-remote-oci operations.
package progress

import (
	"fmt"
	"io"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/charmbracelet/bubbles/progress"
	"github.com/charmbracelet/bubbles/spinner"
	"github.com/charmbracelet/lipgloss"
	"golang.org/x/term"
)

// Reporter emits phase labels, spinners, and byte progress bars.
type Reporter struct {
	w      io.Writer
	fancy  bool
	prefix string
	mu     sync.Mutex

	spinStop chan struct{}
	bar      progress.Model
}

// Config controls how progress is rendered.
type Config struct {
	// Fancy enables lipgloss, spinners, and gradient bars when w is a color TTY.
	Fancy bool
	// Prefix is prepended to plain-text lines (e.g. "remote: " for git).
	Prefix string
}

// DefaultConfig returns settings suitable for stderr during git push/fetch.
func DefaultConfig() Config {
	w := int(os.Stderr.Fd())
	fancy := term.IsTerminal(w) && os.Getenv("GIT_REMOTE_OCI_PLAIN") == ""
	return Config{Fancy: fancy, Prefix: "remote: "}
}

// Nop returns a reporter that discards all output.
func Nop() *Reporter {
	return &Reporter{w: io.Discard}
}

// New builds a reporter writing to w.
func New(w io.Writer, cfg Config) *Reporter {
	bar := progress.New(
		progress.WithGradient("#FF6B9D", "#FEAC5E"),
		progress.WithWidth(44),
		progress.WithoutPercentage(),
	)
	return &Reporter{
		w:      w,
		fancy:  cfg.Fancy,
		prefix: cfg.Prefix,
		bar:    bar,
	}
}

// Phase prints a new major step and ends any active spinner.
func (r *Reporter) Phase(title string) {
	r.stopSpinnerLocked()
	if r.w == io.Discard {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.fancy {
		style := lipgloss.NewStyle().
			Bold(true).
			Foreground(lipgloss.Color("#E879F9")).
			MarginTop(1)
		fmt.Fprintf(r.w, "\n%s\n", style.Render("▸ "+title))
		return
	}
	fmt.Fprintf(r.w, "%s%s\n", r.plainPrefix(), title)
}

// Detail logs a sub-step (indented when fancy).
func (r *Reporter) Detail(msg string) {
	if r.w == io.Discard {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.fancy {
		style := lipgloss.NewStyle().Foreground(lipgloss.Color("#A8A29E")).MarginLeft(2)
		fmt.Fprintf(r.w, "%s\n", style.Render("  "+msg))
		return
	}
	fmt.Fprintf(r.w, "%s  %s\n", r.plainPrefix(), msg)
}

// StartSpinner shows an animated spinner until StopSpinner is called.
func (r *Reporter) StartSpinner(msg string) {
	r.stopSpinnerLocked()
	if r.w == io.Discard {
		return
	}
	if !r.fancy {
		fmt.Fprintf(r.w, "%s%s …\n", r.plainPrefix(), msg)
		return
	}
	stop := make(chan struct{})
	r.spinStop = stop
	s := spinner.New()
	s.Spinner = spinner.Points
	s.Style = lipgloss.NewStyle().Foreground(lipgloss.Color("#67E8F9"))
	go func() {
		tick := time.NewTicker(90 * time.Millisecond)
		defer tick.Stop()
		for {
			select {
			case <-stop:
				r.mu.Lock()
				_, _ = fmt.Fprint(r.w, "\r\033[K")
				r.mu.Unlock()
				return
			case <-tick.C:
				r.mu.Lock()
				_, _ = fmt.Fprintf(r.w, "\r%s %s", s.View(), lipgloss.NewStyle().Foreground(lipgloss.Color("#E7E5E4")).Render(msg))
				r.mu.Unlock()
			}
		}
	}()
}

// StopSpinner clears the spinner line.
func (r *Reporter) StopSpinner() {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.stopSpinnerLocked()
}

func (r *Reporter) stopSpinnerLocked() {
	if r.spinStop != nil {
		close(r.spinStop)
		r.spinStop = nil
	}
}

// ByteProgress updates an inline upload/download bar (current/total bytes).
func (r *Reporter) ByteProgress(label string, current, total int64) {
	if r.w == io.Discard || total <= 0 {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	pct := float64(current) / float64(total)
	if pct > 1 {
		pct = 1
	}
	if r.fancy {
		r.bar.SetPercent(pct)
		name := lipgloss.NewStyle().Foreground(lipgloss.Color("#FDE68A")).Render(label)
		size := lipgloss.NewStyle().Foreground(lipgloss.Color("#94A3B8")).Render(
			fmt.Sprintf("%s / %s", humanBytes(current), humanBytes(total)),
		)
		_, _ = fmt.Fprintf(r.w, "\r\033[K  %s %s %s", name, r.bar.View(), size)
		return
	}
	fmt.Fprintf(r.w, "\r%s%s %3.0f%% (%s / %s)",
		r.plainPrefix(), label, pct*100, humanBytes(current), humanBytes(total))
}

// ByteFinish ends a byte progress line with a newline.
func (r *Reporter) ByteFinish(label string) {
	if r.w == io.Discard {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.fancy {
		ok := lipgloss.NewStyle().Foreground(lipgloss.Color("#86EFAC")).Render("✓")
		_, _ = fmt.Fprintf(r.w, "\r\033[K  %s %s %s\n", ok, label, lipgloss.NewStyle().Foreground(lipgloss.Color("#94A3B8")).Render("done"))
		return
	}
	fmt.Fprintf(r.w, "%s%s done\n", r.plainPrefix(), label)
}

// Done prints a success line for the whole operation.
func (r *Reporter) Done(msg string) {
	r.StopSpinner()
	if r.w == io.Discard {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.fancy {
		style := lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("#4ADE80"))
		fmt.Fprintf(r.w, "\n%s\n", style.Render("✓ "+msg))
		return
	}
	fmt.Fprintf(r.w, "%s%s\n", r.plainPrefix(), msg)
}

func (r *Reporter) plainPrefix() string {
	return r.prefix
}

// CountingReader wraps r and drives ByteProgress; total may be 0 for indeterminate.
func CountingReader(r io.Reader, total int64, rep *Reporter, label string) io.Reader {
	if rep == nil || rep.w == io.Discard {
		return r
	}
	return &countingReader{r: r, total: total, rep: rep, label: label}
}

type countingReader struct {
	r       io.Reader
	total   int64
	rep     *Reporter
	label   string
	read    int64
	lastPct float64
}

func (c *countingReader) Read(p []byte) (int, error) {
	n, err := c.r.Read(p)
	if n > 0 {
		c.read += int64(n)
		if c.total > 0 {
			pct := float64(c.read) / float64(c.total)
			if pct-c.lastPct >= 0.02 || c.read == c.total {
				c.rep.ByteProgress(c.label, c.read, c.total)
				c.lastPct = pct
			}
		} else {
			c.rep.Detail(fmt.Sprintf("%s: %s", c.label, humanBytes(c.read)))
		}
	}
	return n, err
}

func humanBytes(n int64) string {
	const unit = 1024
	if n < unit {
		return fmt.Sprintf("%d B", n)
	}
	div, exp := int64(unit), 0
	for v := n / unit; v >= unit; v /= unit {
		div *= unit
		exp++
	}
	return fmt.Sprintf("%.1f %ciB", float64(n)/float64(div), "KMGTPE"[exp])
}

// FileSize returns the size of path or 0 if unknown.
func FileSize(path string) int64 {
	st, err := os.Stat(path)
	if err != nil {
		return 0
	}
	return st.Size()
}

// FileSizeLabel returns a human-readable size for path.
func FileSizeLabel(path string) string {
	return humanBytes(FileSize(path))
}

// TimingEnabled reports whether phase timings are logged (GIT_REMOTE_OCI_TIMING=1).
func TimingEnabled() bool {
	return os.Getenv("GIT_REMOTE_OCI_TIMING") != ""
}

// Timed runs fn and logs elapsed time when timing is enabled.
func (r *Reporter) Timed(label string, fn func() error) error {
	if !TimingEnabled() {
		return fn()
	}
	start := time.Now()
	err := fn()
	r.Detail(fmt.Sprintf("%s %s", label, time.Since(start).Round(time.Millisecond)))
	return err
}

// ShortDigest abbreviates an OCI digest for display.
func ShortDigest(d string) string {
	d = strings.TrimPrefix(d, "sha256:")
	if len(d) > 12 {
		return d[:12]
	}
	return d
}
