package progress

import (
	"fmt"
	"io"
	"sync"

	"github.com/charmbracelet/lipgloss"
)

// ParallelBars renders multiple byte-progress lines that update concurrently.
type ParallelBars struct {
	rep        *Reporter
	mu         sync.Mutex
	slots      map[string]*parallelSlot
	order      []string
	linesDrawn int
}

type parallelSlot struct {
	label          string
	current, total int64
	done           bool
}

// NewParallelBars creates a tracker for concurrent uploads/downloads.
func NewParallelBars(rep *Reporter) *ParallelBars {
	if rep == nil {
		rep = Nop()
	}
	return &ParallelBars{rep: rep, slots: make(map[string]*parallelSlot)}
}

// Register adds a slot before starting a transfer. id must be unique.
func (p *ParallelBars) Register(id, label string, total int64) {
	if p.rep.w == io.Discard {
		return
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if _, ok := p.slots[id]; !ok {
		p.order = append(p.order, id)
	}
	p.slots[id] = &parallelSlot{label: label, total: total}
	p.redrawLocked()
}

// Finish marks a slot complete and refreshes the display.
func (p *ParallelBars) Finish(id string) {
	if p.rep.w == io.Discard {
		return
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	s, ok := p.slots[id]
	if !ok {
		return
	}
	s.done = true
	if s.total > 0 {
		s.current = s.total
	}
	if p.rep.fancy {
		p.redrawLocked()
		return
	}
	p.rep.Detail(s.label + " done")
}

// Reader wraps r and updates this slot's progress.
func (p *ParallelBars) Reader(r io.Reader, total int64, id, label string) io.Reader {
	p.Register(id, label, total)
	return &parallelReader{p: p, id: id, r: r, total: total}
}

type parallelReader struct {
	p       *ParallelBars
	id      string
	r       io.Reader
	total   int64
	read    int64
	lastPct float64
}

func (pr *parallelReader) Read(b []byte) (int, error) {
	n, err := pr.r.Read(b)
	if n > 0 {
		pr.read += int64(n)
		if pr.total > 0 {
			pct := float64(pr.read) / float64(pr.total)
			if pct-pr.lastPct >= 0.02 || pr.read == pr.total {
				pr.p.update(pr.id, pr.read, pr.total)
				pr.lastPct = pct
			}
		} else {
			pr.p.update(pr.id, pr.read, 0)
		}
	}
	if err == io.EOF && pr.total > 0 {
		pr.p.update(pr.id, pr.total, pr.total)
	}
	return n, err
}

func (p *ParallelBars) update(id string, current, total int64) {
	if p.rep.w == io.Discard {
		return
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if s, ok := p.slots[id]; ok {
		s.current = current
		if total > 0 {
			s.total = total
		}
	}
	if p.rep.fancy {
		p.redrawLocked()
	}
}

func (p *ParallelBars) redrawLocked() {
	if p.rep.w == io.Discard || len(p.order) == 0 {
		return
	}
	if p.rep.fancy {
		if p.linesDrawn > 0 {
			_, _ = fmt.Fprintf(p.rep.w, "\033[%dA", p.linesDrawn)
		}
		p.linesDrawn = 0
		for _, id := range p.order {
			s := p.slots[id]
			if s == nil {
				continue
			}
			_, _ = fmt.Fprintf(p.rep.w, "\r\033[K%s\n", p.formatFancyLine(s))
			p.linesDrawn++
		}
		return
	}
	// Plain: only print lines that just finished to avoid spam.
}

func (p *ParallelBars) formatFancyLine(s *parallelSlot) string {
	if s.done {
		ok := lipgloss.NewStyle().Foreground(lipgloss.Color("#86EFAC")).Render("✓")
		return fmt.Sprintf("  %s %s %s", ok, lipgloss.NewStyle().Foreground(lipgloss.Color("#FDE68A")).Render(s.label),
			lipgloss.NewStyle().Foreground(lipgloss.Color("#94A3B8")).Render("done"))
	}
	pct := float64(0)
	if s.total > 0 {
		pct = float64(s.current) / float64(s.total)
		if pct > 1 {
			pct = 1
		}
	}
	p.rep.bar.SetPercent(pct)
	name := lipgloss.NewStyle().Foreground(lipgloss.Color("#FDE68A")).Render(s.label)
	size := lipgloss.NewStyle().Foreground(lipgloss.Color("#94A3B8")).Render(
		fmt.Sprintf("%s / %s", humanBytes(s.current), humanBytes(s.total)),
	)
	return fmt.Sprintf("  %s %s %s", name, p.rep.bar.View(), size)
}
