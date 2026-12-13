package main

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"strings"
	"syscall"

	"github.com/shayan15sa/desktop-audio-mic/internal/backend"
	"github.com/shayan15sa/desktop-audio-mic/internal/cli"
)

func main() {
	os.Exit(run())
}

func printErr(err error) {
	msg := strings.TrimSpace(err.Error())
	if msg == "" {
		msg = "unexpected error"
	}
	fmt.Fprintf(os.Stderr, "Error: %s\n", msg)
}

func promptWithContext(ctx context.Context, in *bufio.Reader, out io.Writer, title string, items []backend.Output) (backend.Output, bool, bool, error) {
	type result struct {
		selected backend.Output
		ok       bool
		err      error
	}
	ch := make(chan result, 1)
	go func() {
		sel, ok, err := cli.PromptChoice(in, out, title, items)
		ch <- result{selected: sel, ok: ok, err: err}
	}()

	select {
	case <-ctx.Done():
		return backend.Output{}, false, true, nil
	case r := <-ch:
		return r.selected, r.ok, false, r.err
	}
}

func run() int {
	b := backend.New()
	if closer, ok := b.(interface{ Close() error }); ok {
		defer func() {
			_ = closer.Close()
		}()
	}

	if err := b.CheckPrerequisites(); err != nil {
		printErr(err)
		return 1
	}

	outputs, err := b.ListOutputs()
	if err != nil {
		printErr(err)
		return 1
	}
	if len(outputs) == 0 {
		printErr(errors.New("no outputs found"))
		return 1
	}

	ctx, stopSignals := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stopSignals()

	reader := bufio.NewReader(os.Stdin)
	fmt.Println()
	selected, ok, interrupted, err := promptWithContext(ctx, reader, os.Stdout, "Which output do you want to share?", outputs)
	if interrupted {
		fmt.Println()
		return 0
	}
	if err != nil {
		printErr(err)
		return 1
	}
	if !ok {
		return 0
	}

	var sess backend.Session
	if dc, ok := b.(backend.DestinationChooser); ok {
		cables, err := dc.ListDestinations()
		if err != nil {
			printErr(err)
			return 1
		}
		dest := cables[0]
		if len(cables) > 1 {
			fmt.Println()
			chosenCable, ok, interrupted, err := promptWithContext(ctx, reader, os.Stdout, "Which virtual cable?", cables)
			if interrupted {
				fmt.Println()
				return 0
			}
			if err != nil {
				printErr(err)
				return 1
			}
			if !ok {
				return 0
			}
			dest = chosenCable
		}
		sess, err = dc.StartTo(ctx, selected.ID, dest.ID)
		if err != nil {
			printErr(err)
			return 1
		}
	} else {
		sess, err = b.Start(ctx, selected.ID)
		if err != nil {
			printErr(err)
			return 1
		}
	}

	micName := sess.MicName()
	fmt.Printf("\nSharing %q -> %q\n", selected.Name, micName)
	fmt.Printf("In OBS or your call app, select %q as the microphone.\n", micName)
	fmt.Print("Press Enter or Ctrl+C to stop sharing.\n\n")

	enterCh := make(chan struct{}, 1)
	go func() {
		for {
			line, rerr := reader.ReadString('\n')
			if strings.Contains(line, "\n") {
				enterCh <- struct{}{}
				return
			}
			if rerr != nil {
				return
			}
		}
	}()

	warningsCh := sess.Warnings()
	for {
		select {
		case msg, ok := <-warningsCh:
			if !ok {
				warningsCh = nil
				continue
			}
			fmt.Fprintln(os.Stderr, msg)
		case <-enterCh:
			if err := sess.Stop(); err != nil {
				printErr(err)
				return 1
			}
			fmt.Println(sess.StopMessage())
			return 0
		case <-ctx.Done():
			fmt.Println()
			if err := sess.Stop(); err != nil {
				printErr(err)
				return 1
			}
			fmt.Println(sess.StopMessage())
			return 0
		case serr, ok := <-sess.Done():
			if ok && serr != nil {
				printErr(serr)
				_ = sess.Stop()
				return 1
			}
			fmt.Println(sess.StopMessage())
			return 0
		}
	}
}
