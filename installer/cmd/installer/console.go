package main

import (
	"fmt"
	"io"
	"strings"

	"localaiserver/installer/internal/bundle"
)

// consoleReporter mirrors progress in the bootstrap window, so that the
// window explains itself and a failure stays readable after the browser
// was closed. It uses plain words instead of symbols because console fonts
// on Windows lack many glyphs.
type consoleReporter struct {
	out    io.Writer
	titles map[string]string
}

func newConsoleReporter(out io.Writer, components []bundle.Component) consoleReporter {
	titles := make(map[string]string, len(components))
	for _, c := range components {
		titles[c.ID] = c.Title
	}
	return consoleReporter{out: out, titles: titles}
}

func (c consoleReporter) Start(id string) {
	fmt.Fprintf(c.out, "[läuft]  %s …\n", c.titles[id])
}

func (c consoleReporter) Succeed(id string) {
	fmt.Fprintf(c.out, "[fertig] %s\n", c.titles[id])
}

func (c consoleReporter) Fail(id, detail string) {
	fmt.Fprintf(c.out, "[Fehler] %s\n", c.titles[id])
	for _, line := range strings.Split(strings.TrimRight(detail, "\n"), "\n") {
		fmt.Fprintf(c.out, "         %s\n", line)
	}
}

// reporters forwards every event to each reporter in order.
type reporters []bundle.Reporter

func (rs reporters) Start(id string) {
	for _, r := range rs {
		r.Start(id)
	}
}

func (rs reporters) Succeed(id string) {
	for _, r := range rs {
		r.Succeed(id)
	}
}

func (rs reporters) Fail(id, detail string) {
	for _, r := range rs {
		r.Fail(id, detail)
	}
}
