// Command amux-spike is a throwaway PTY recorder and emulator renderer used
// to capture agent TUI screens for the waiting-detection spike. It is not
// part of amux proper.
package main

import (
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"
	"time"

	"charm.land/cvt"
	"github.com/creack/pty"
	"github.com/hinshun/vt10x"
)

func main() {
	out := flag.String("out", "spike.raw", "raw output file (capture mode)")
	in := flag.String("in", "", "capture file to render (render mode)")
	render := flag.String("render", "", "render an existing capture with cvt or vt10x")
	timeout := flag.Duration("timeout", 5*time.Second, "capture duration")
	rows := flag.Int("rows", 40, "terminal rows")
	cols := flag.Int("cols", 120, "terminal columns")
	input := flag.String("input", "", "input to write after 1s (a CR is appended)")
	flag.Parse()

	if *render != "" {
		if *in == "" {
			fmt.Fprintln(os.Stderr, "amux-spike: -render requires -in")
			os.Exit(2)
		}
		data, err := os.ReadFile(*in)
		if err != nil {
			fmt.Fprintf(os.Stderr, "amux-spike: %v\n", err)
			os.Exit(1)
		}
		switch *render {
		case "cvt":
			fmt.Print(renderCVT(data, *cols, *rows))
		case "vt10x":
			fmt.Print(renderVT10x(data, *cols, *rows))
		default:
			fmt.Fprintf(os.Stderr, "amux-spike: unknown renderer %q\n", *render)
			os.Exit(2)
		}
		return
	}

	args := flag.Args()
	if len(args) == 0 {
		fmt.Fprintln(os.Stderr, "usage: amux-spike [flags] -- command [args...]")
		os.Exit(2)
	}

	f, err := os.Create(*out)
	if err != nil {
		fmt.Fprintf(os.Stderr, "amux-spike: %v\n", err)
		os.Exit(1)
	}
	defer f.Close()

	c := exec.Command(args[0], args[1:]...)
	c.Env = append(os.Environ(), "TERM=xterm-256color")

	ptmx, err := pty.StartWithSize(c, &pty.Winsize{Rows: uint16(*rows), Cols: uint16(*cols)})
	if err != nil {
		fmt.Fprintf(os.Stderr, "amux-spike: %v\n", err)
		os.Exit(1)
	}
	defer func() {
		ptmx.Close()
		c.Wait()
	}()

	if *input != "" {
		go func() {
			time.Sleep(time.Second)
			ptmx.Write([]byte(*input + "\r"))
		}()
	}

	done := make(chan struct{})
	go func() {
		io.Copy(f, ptmx)
		close(done)
	}()

	select {
	case <-done:
	case <-time.After(*timeout):
	}
	// Hard kill: a graceful interrupt lets the TUI emit its restore
	// sequences, which erases the final screen we want to analyze.
	c.Process.Kill()

	if st, err := f.Stat(); err == nil {
		fmt.Fprintf(os.Stderr, "captured %d bytes to %s\n", st.Size(), *out)
	}
}

// renderCVT feeds data through charm.land/cvt and returns the visible screen
// as plain text, one line per row.
func renderCVT(data []byte, cols, rows int) string {
	e := cvt.NewEmulator(cols, rows)
	// The emulator writes responses to terminal queries into an internal
	// pipe; without a reader, Write blocks once a query appears.
	go io.Copy(io.Discard, e)
	e.Write(data)

	var b strings.Builder
	fmt.Fprintf(&b, "[alt-screen=%v cursor=%v]\n", e.IsAltScreen(), e.CursorPosition())
	for y := 0; y < rows; y++ {
		var line strings.Builder
		for x := 0; x < cols; x++ {
			c := e.CellAt(x, y)
			if c == nil || c.Content == "" {
				line.WriteByte(' ')
				continue
			}
			line.WriteString(c.Content)
			if c.Width > 1 {
				x += c.Width - 1
			}
		}
		b.WriteString(strings.TrimRight(line.String(), " "))
		b.WriteByte('\n')
	}
	return b.String()
}

// renderVT10x feeds data through vt10x and returns the visible screen as
// plain text, one line per row.
func renderVT10x(data []byte, cols, rows int) string {
	t := vt10x.New(vt10x.WithSize(cols, rows))
	t.Write(data)

	var b strings.Builder
	cur := t.Cursor()
	fmt.Fprintf(&b, "[cursor=(%d,%d) hidden=%v]\n", cur.X, cur.Y, !t.CursorVisible())
	for y := 0; y < rows; y++ {
		var line strings.Builder
		for x := 0; x < cols; x++ {
			line.WriteRune(t.Cell(x, y).Char)
		}
		b.WriteString(strings.TrimRight(line.String(), " "))
		b.WriteByte('\n')
	}
	return b.String()
}
