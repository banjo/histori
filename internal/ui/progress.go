package ui

import (
	"bytes"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"charm.land/bubbles/v2/progress"
	"github.com/charmbracelet/colorprofile"
	"github.com/charmbracelet/x/ansi"
	"golang.org/x/term"
)

// ProgressDelay is how long a run goes before its bars appear: shorter
// runs (the common no-op ingest) never draw anything.
const ProgressDelay = time.Second

// progressInterval is the shortest time between two redraws.
const progressInterval = 100 * time.Millisecond

// Progress draws one bar per source ("hermes  ████░░░░  312/862
// sessions") on a terminal stream, once the run has taken Delay, and
// erases them on Close. Only create one when Mode says the stream is a
// styled terminal; it is not safe for concurrent use.
type Progress struct {
	w       io.Writer
	profile colorprofile.Profile
	width   int
	delay   time.Duration
	now     func() time.Time

	start time.Time
	last  time.Time
	rows  []progressRow
	drawn int // lines on screen
	bar   progress.Model
}

type progressRow struct {
	key, label  string
	done, total int
}

// ProgressOptions tune a Progress; the zero value is the real terminal
// behaviour.
type ProgressOptions struct {
	// Delay before the first draw (default ProgressDelay; negative draws
	// at once).
	Delay time.Duration
	// Width is the terminal's column count (default: asked of the stream,
	// else 80).
	Width int
	// Now is the clock (default time.Now).
	Now func() time.Time
}

// NewProgress returns bars that draw on w with the color profile
// (colorprofile.NoTTY draws them without color). The delay starts now.
func NewProgress(w io.Writer, profile colorprofile.Profile, o ProgressOptions) *Progress {
	if o.Delay == 0 {
		o.Delay = ProgressDelay
	}
	if o.Width <= 0 {
		o.Width = 80
		if f, ok := w.(*os.File); ok {
			if c, _, err := term.GetSize(int(f.Fd())); err == nil && c > 0 {
				o.Width = c
			}
		}
	}
	if o.Now == nil {
		o.Now = time.Now
	}
	return &Progress{w: w, profile: profile, width: o.Width, delay: o.Delay, now: o.Now, start: o.Now(),
		bar: progress.New(progress.WithDefaultBlend(), progress.WithFillCharacters(progress.DefaultFullCharFullBlock,
			progress.DefaultEmptyCharBlock), progress.WithoutPercentage())}
}

// Update sets the row key (shown as label) to done of total and redraws
// when due. A row is added only once it has something to do.
func (p *Progress) Update(key, label string, done, total int) {
	i := 0
	for i < len(p.rows) && p.rows[i].key != key {
		i++
	}
	if i == len(p.rows) {
		if total == 0 {
			return
		}
		p.rows = append(p.rows, progressRow{key: key, label: label})
	}
	p.rows[i].done, p.rows[i].total = done, total
	now := p.now()
	if now.Sub(p.start) < p.delay || (p.drawn > 0 && now.Sub(p.last) < progressInterval) {
		return
	}
	p.last = now
	p.draw()
}

// Close erases the bars and restores the cursor; it is safe to call more
// than once, on nil, and when nothing was drawn.
func (p *Progress) Close() {
	if p == nil || p.drawn == 0 {
		return
	}
	io.WriteString(p.w, p.home()+ansi.EraseScreenBelow+ansi.ShowCursor)
	p.drawn = 0
}

// home moves the cursor to the start of the first drawn line.
func (p *Progress) home() string {
	s := "\r"
	if p.drawn > 1 {
		s += ansi.CursorUp(p.drawn - 1)
	}
	return s
}

func (p *Progress) draw() {
	labelW, countW := 0, 0
	for _, r := range p.rows {
		labelW = max(labelW, min(ansi.StringWidth(r.label), 24))
		countW = max(countW, len(fmt.Sprint(r.total)))
	}
	// label, two spaces, bar, two spaces, "done/total sessions"; one
	// column spare so a full line never wraps.
	tail := 2*countW + len("/ sessions")
	barW := min(40, p.width-labelW-tail-5)
	var b strings.Builder
	if p.drawn == 0 {
		b.WriteString(ansi.HideCursor)
	} else {
		b.WriteString(p.home())
	}
	for i, r := range p.rows {
		if i > 0 {
			b.WriteString("\n")
		}
		b.WriteString(ansi.EraseEntireLine)
		label := ansi.Truncate(r.label, labelW, "…")
		line := label + strings.Repeat(" ", labelW-ansi.StringWidth(label)) + "  "
		if barW >= 5 {
			p.bar.SetWidth(barW)
			line += p.colored(p.bar.ViewAs(float64(r.done)/float64(r.total))) + "  "
		}
		line += fmt.Sprintf("%*d/%d sessions", countW, r.done, r.total)
		b.WriteString(ansi.Truncate(line, p.width-1, ""))
	}
	io.WriteString(p.w, b.String())
	p.drawn = len(p.rows)
}

// colored downsamples s to the profile (none at all for NoTTY).
func (p *Progress) colored(s string) string {
	var buf bytes.Buffer
	cw := &colorprofile.Writer{Forward: &buf, Profile: p.profile}
	io.WriteString(cw, s)
	return buf.String()
}
