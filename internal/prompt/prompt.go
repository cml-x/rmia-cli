// Package prompt asks the person at a terminal: a list to move in with the arrow keys, or a line
// to type.
package prompt

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"

	"golang.org/x/term"
)

// ErrCancelled is the answer of a person who left the question with Escape, q or Ctrl+C.
var ErrCancelled = errors.New("cancelled")

// rows is how many items of a list show at once; the others come into view as the person moves.
const rows = 10

// Terminal asks through In, a terminal, and writes the questions to Out, the same terminal.
type Terminal struct {
	In  *os.File
	Out io.Writer
}

// Choose shows the items under the title and gives the index of the one chosen with Enter.
// The arrows (or k and j) move; current is the item selected at first.
func (t Terminal) Choose(title string, items []string, current int) (int, error) {
	if len(items) == 0 {
		return 0, errors.New("nothing to choose from")
	}
	state, err := term.MakeRaw(int(t.In.Fd()))
	if err != nil {
		return 0, err
	}
	defer term.Restore(int(t.In.Fd()), state)

	at := min(max(current, 0), len(items)-1)
	top := 0
	shown := min(rows, len(items))
	fmt.Fprintf(t.Out, "%s  (arrows to move, Enter to choose, Esc to leave)\r\n\x1b[?25l", title)
	defer fmt.Fprint(t.Out, "\x1b[?25h")
	draw := func(first bool) {
		if !first {
			fmt.Fprintf(t.Out, "\x1b[%dA", shown)
		}
		if at < top {
			top = at
		} else if at >= top+shown {
			top = at - shown + 1
		}
		for i := top; i < top+shown; i++ {
			if i == at {
				fmt.Fprintf(t.Out, "\r\x1b[2K\x1b[38;2;15;98;254m> %s\x1b[0m\r\n", items[i])
			} else {
				fmt.Fprintf(t.Out, "\r\x1b[2K  %s\r\n", items[i])
			}
		}
	}
	draw(true)
	buf := make([]byte, 8)
	for {
		n, err := t.In.Read(buf)
		if err != nil {
			return 0, err
		}
		key := string(buf[:n])
		switch {
		case key == "\r" || key == "\n":
			return at, nil
		case key == "\x03" || key == "\x1b" || key == "q":
			return 0, ErrCancelled
		case key == "\x1b[A" || key == "\x1bOA" || key == "k":
			at = (at - 1 + len(items)) % len(items)
		case key == "\x1b[B" || key == "\x1bOB" || key == "j":
			at = (at + 1) % len(items)
		default:
			continue
		}
		draw(false)
	}
}

// Ask shows the question and gives the line typed, without its spaces around. An end of input
// with nothing typed is ErrCancelled.
func (t Terminal) Ask(question string) (string, error) {
	fmt.Fprint(t.Out, question)
	line, err := bufio.NewReader(t.In).ReadString('\n')
	if err != nil && line == "" {
		fmt.Fprintln(t.Out)
		return "", ErrCancelled
	}
	return strings.TrimSpace(line), nil
}
