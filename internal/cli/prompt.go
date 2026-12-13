package cli

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"

	"github.com/shayan15sa/desktop-audio-mic/internal/backend"
)

// RenderMenu formats a numbered device selection menu.
// Default items are suffixed with "   (default)".
func RenderMenu(title string, items []backend.Output) string {
	var b strings.Builder
	b.WriteString(title)
	b.WriteString("\n\n")
	for i, item := range items {
		if item.IsDefault {
			fmt.Fprintf(&b, "  %d) %s   (default)\n", i+1, item.Name)
		} else {
			fmt.Fprintf(&b, "  %d) %s\n", i+1, item.Name)
		}
	}
	b.WriteByte('\n')
	return b.String()
}

// DefaultIndex returns the 1-based index of the first item marked IsDefault, or 0 if none.
func DefaultIndex(items []backend.Output) int {
	for i, item := range items {
		if item.IsDefault {
			return i + 1
		}
	}
	return 0
}

// ParseSelection parses a line of user input against a 1-based menu of length count.
// defaultIdx (1-based, or 0 if none) is selected when input is empty.
// Returns (index0Based, quit, valid).
func ParseSelection(line string, count, defaultIdx int) (idx int, quit bool, valid bool) {
	trimmed := strings.TrimSpace(line)
	if trimmed == "" {
		if defaultIdx >= 1 && defaultIdx <= count {
			return defaultIdx - 1, false, true
		}
		return -1, false, false
	}
	if strings.EqualFold(trimmed, "q") {
		return -1, true, true
	}
	n, err := strconv.Atoi(trimmed)
	if err != nil || n < 1 || n > count {
		return -1, false, false
	}
	return n - 1, false, true
}

// PromptChoice renders the menu and prompts the user until a valid choice is made,
// 'q' is entered, or EOF is reached.
// Returns (selected, true, nil) on choice, or (zero, false, nil) on quit/EOF.
func PromptChoice(in *bufio.Reader, out io.Writer, title string, items []backend.Output) (backend.Output, bool, error) {
	if len(items) == 0 {
		return backend.Output{}, false, errors.New("no items available to choose from")
	}

	if _, err := io.WriteString(out, RenderMenu(title, items)); err != nil {
		return backend.Output{}, false, err
	}

	defaultIdx := DefaultIndex(items)
	for {
		if defaultIdx > 0 {
			if _, err := fmt.Fprintf(out, "Enter number [%d]: ", defaultIdx); err != nil {
				return backend.Output{}, false, err
			}
		} else {
			if _, err := io.WriteString(out, "Enter number: "); err != nil {
				return backend.Output{}, false, err
			}
		}

		line, err := in.ReadString('\n')
		if err != nil && !errors.Is(err, io.EOF) {
			return backend.Output{}, false, err
		}
		if errors.Is(err, io.EOF) && strings.TrimSpace(line) == "" {
			return backend.Output{}, false, nil
		}

		idx, quit, valid := ParseSelection(line, len(items), defaultIdx)
		if quit {
			return backend.Output{}, false, nil
		}
		if valid {
			return items[idx], true, nil
		}

		if errors.Is(err, io.EOF) {
			return backend.Output{}, false, nil
		}

		if _, werr := fmt.Fprintf(out, "Invalid choice. Enter a number between 1 and %d, or 'q' to quit.\n", len(items)); werr != nil {
			return backend.Output{}, false, werr
		}
	}
}
