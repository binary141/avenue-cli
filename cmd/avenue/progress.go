package main

import (
	"fmt"
	"io"
	"os"

	"golang.org/x/term"
)

// progress shows how far a transfer has got, redrawn in place on one line. It
// shows a percentage when the total size is known, and the bytes so far when it
// isn't. It draws nothing unless enabled, so output that isn't a terminal, such
// as a pipe or a log file, stays free of control characters.
type progress struct {
	w       io.Writer
	label   string
	total   int64 // the expected size, or unknownSize
	done    int64
	shown   string // the text last drawn, or "" before the first draw
	enabled bool
}

// newProgress returns a progress for a transfer of total bytes, or of unknownSize
// bytes, drawn to w when enabled is true.
func newProgress(w io.Writer, label string, total int64, enabled bool) *progress {
	return &progress{w: w, label: label, total: total, enabled: enabled}
}

// terminalWriter reports whether w is a terminal, where progress can be redrawn.
func terminalWriter(w io.Writer) bool {
	f, ok := w.(*os.File)
	return ok && term.IsTerminal(int(f.Fd()))
}

// Write counts the bytes that pass through, so a progress can wrap a reader
// with io.TeeReader.
func (p *progress) Write(b []byte) (int, error) {
	p.set(p.done + int64(len(b)))
	return len(b), nil
}

// set records that done bytes of the transfer are complete, and redraws when
// the text shown has changed.
func (p *progress) set(done int64) {
	p.done = done
	if !p.enabled {
		return
	}
	var text string
	if p.total == unknownSize {
		text = formatSize(done)
	} else {
		pct := 100
		if p.total > 0 {
			pct = int(min(max(done, 0)*100/p.total, 100))
		}
		text = fmt.Sprintf("%3d%%", pct)
	}
	if text == p.shown {
		return
	}
	p.shown = text
	_, _ = fmt.Fprintf(p.w, "\r%s %s", p.label, text)
}

// finish ends the progress line, so the next output starts on its own line. When
// complete is true and the size was known, it first draws 100%. When the
// transfer failed and nothing was drawn, it writes nothing.
func (p *progress) finish(complete bool) {
	if !p.enabled || (!complete && p.shown == "") {
		return
	}
	if complete && p.total != unknownSize {
		p.set(p.total)
	}
	_, _ = fmt.Fprintln(p.w)
}
