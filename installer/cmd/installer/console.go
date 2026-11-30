package main

import (
	"fmt"
	"io"
	"strings"

	"localaiserver/installer/internal/progress"
	"localaiserver/installer/internal/setup"
)

// consoleReporter mirrors progress in the console window, so that the window
// explains itself and a failure stays readable after the browser was
// closed. It uses words instead of symbols because console fonts on Windows
// lack many glyphs. Live notes such as download progress are not printed;
// the last note appears with the success line. Like all reporters it is
// called from one goroutine only.
type consoleReporter struct {
	out    io.Writer
	titles map[string]string
	notes  map[string]string
}

func newConsoleReporter(out io.Writer, steps []progress.Step) consoleReporter {
	titles := make(map[string]string, len(steps))
	for _, s := range steps {
		titles[s.ID] = s.Title
	}
	return consoleReporter{out: out, titles: titles, notes: map[string]string{}}
}

func (c consoleReporter) Start(id string) {
	delete(c.notes, id)
	fmt.Fprintf(c.out, "[läuft]  %s …\n", c.titles[id])
}

func (c consoleReporter) Note(id, note string) { c.notes[id] = note }

func (c consoleReporter) Succeed(id string) {
	if note := c.notes[id]; note != "" {
		fmt.Fprintf(c.out, "[fertig] %s (%s)\n", c.titles[id], note)
		return
	}
	fmt.Fprintf(c.out, "[fertig] %s\n", c.titles[id])
}

func (c consoleReporter) Skip(id, note string) {
	fmt.Fprintf(c.out, "[entfällt] %s (%s)\n", c.titles[id], note)
}

func (c consoleReporter) Fail(id, detail string) {
	fmt.Fprintf(c.out, "[Fehler] %s\n", c.titles[id])
	for _, line := range strings.Split(strings.TrimRight(detail, "\n"), "\n") {
		fmt.Fprintf(c.out, "         %s\n", line)
	}
}

// reporters forwards every event to each reporter in order.
type reporters []setup.Reporter

func (rs reporters) Start(id string) {
	for _, r := range rs {
		r.Start(id)
	}
}

func (rs reporters) Note(id, note string) {
	for _, r := range rs {
		r.Note(id, note)
	}
}

func (rs reporters) Succeed(id string) {
	for _, r := range rs {
		r.Succeed(id)
	}
}

func (rs reporters) Skip(id, note string) {
	for _, r := range rs {
		r.Skip(id, note)
	}
}

func (rs reporters) Fail(id, detail string) {
	for _, r := range rs {
		r.Fail(id, detail)
	}
}
