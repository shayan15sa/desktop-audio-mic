//go:build linux

package backend

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"syscall"
	"time"
)

type pipewireBackend struct {
	mu       sync.Mutex
	lockFile *os.File
}

// New returns the Linux PipeWire audio backend.
func New() Backend {
	return &pipewireBackend{}
}

func (b *pipewireBackend) acquireLock() error {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.lockFile != nil {
		return nil
	}

	dir := os.Getenv("XDG_RUNTIME_DIR")
	if dir == "" {
		dir = os.TempDir()
	}
	lockPath := filepath.Join(dir, fmt.Sprintf("desktop-audio-mic-%d.lock", os.Getuid()))
	f, err := os.OpenFile(lockPath, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return fmt.Errorf("create instance lock %s: %w", lockPath, err)
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		_ = f.Close()
		if errors.Is(err, syscall.EWOULDBLOCK) || errors.Is(err, syscall.EAGAIN) {
			return errors.New("another instance of desktop-audio-mic is already running")
		}
		return fmt.Errorf("acquire instance lock: %w", err)
	}
	b.lockFile = f
	return nil
}

// Close releases the single-instance lock file.
func (b *pipewireBackend) Close() error {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.lockFile == nil {
		return nil
	}
	_ = syscall.Flock(int(b.lockFile.Fd()), syscall.LOCK_UN)
	err := b.lockFile.Close()
	b.lockFile = nil
	return err
}

func runPWDump(ctx context.Context) ([]byte, error) {
	cctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()

	var stdout, stderr bytes.Buffer
	cmd := exec.CommandContext(cctx, "pw-dump")
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		msg := strings.TrimSpace(stderr.String())
		if msg != "" {
			return nil, fmt.Errorf("pw-dump failed: %s", msg)
		}
		return nil, fmt.Errorf("pw-dump failed: %w", err)
	}
	return stdout.Bytes(), nil
}

func (b *pipewireBackend) CheckPrerequisites() error {
	for _, tool := range []string{"pw-dump", "pw-loopback"} {
		if _, err := exec.LookPath(tool); err != nil {
			return fmt.Errorf("%s not found on PATH; install PipeWire CLI tools (package: pipewire-bin on Debian/Ubuntu or pipewire-utils on Fedora/Arch)", tool)
		}
	}
	if err := b.acquireLock(); err != nil {
		return err
	}

	raw, err := runPWDump(context.Background())
	if err != nil {
		return fmt.Errorf("PipeWire is not running or unreachable (%w)", err)
	}

	exists, err := HasVirtualMic(raw)
	if err != nil {
		return err
	}
	if exists {
		return fmt.Errorf("virtual mic %q already exists (possibly from a crashed session); remove it with \"pkill -f %s\" or restart PipeWire (\"systemctl --user restart pipewire\") and try again", VirtualMicNodeName, VirtualMicNodeName)
	}
	return nil
}

func (b *pipewireBackend) ListOutputs() ([]Output, error) {
	raw, err := runPWDump(context.Background())
	if err != nil {
		return nil, err
	}
	sinks, err := ParsePWDumpSinks(raw)
	if err != nil {
		return nil, err
	}
	if len(sinks) == 0 {
		return nil, errors.New("no outputs found")
	}
	return sinks, nil
}

func (b *pipewireBackend) Start(ctx context.Context, outputID string) (Session, error) {
	if err := b.acquireLock(); err != nil {
		return nil, err
	}

	raw, err := runPWDump(ctx)
	if err != nil {
		return nil, err
	}
	if exists, err := HasVirtualMic(raw); err != nil {
		return nil, err
	} else if exists {
		return nil, fmt.Errorf("virtual mic %q already exists; remove it before starting a new session", VirtualMicNodeName)
	}

	sinks, err := ParsePWDumpSinks(raw)
	if err != nil {
		return nil, err
	}
	outputName := outputID
	found := false
	for _, s := range sinks {
		if s.ID == outputID {
			outputName = s.Name
			found = true
			break
		}
	}
	if !found {
		return nil, fmt.Errorf("selected output %q is no longer available", outputID)
	}

	args, err := BuildLoopbackArgs(outputID)
	if err != nil {
		return nil, err
	}

	stderrBuf := &boundedSyncBuffer{maxBytes: 4096}
	waitCh := make(chan error, 1)
	type startResult struct {
		pid int
		err error
	}
	startedCh := make(chan startResult, 1)

	// Pdeathsig is bound to the creating OS thread in Linux (PR_SET_PDEATHSIG).
	// Lock this goroutine to its OS thread for the entire child lifetime so the
	// kernel does not fire Pdeathsig prematurely when the Go scheduler parks or
	// migrates goroutines.
	go func() {
		runtime.LockOSThread()
		defer runtime.UnlockOSThread()

		cmd := exec.Command("pw-loopback", args...)
		cmd.Stderr = stderrBuf
		cmd.SysProcAttr = &syscall.SysProcAttr{
			Setpgid:   true,
			Pdeathsig: syscall.SIGTERM,
		}
		if err := cmd.Start(); err != nil {
			startedCh <- startResult{err: err}
			waitCh <- err
			close(waitCh)
			return
		}
		startedCh <- startResult{pid: cmd.Process.Pid}
		waitCh <- cmd.Wait()
		close(waitCh)
	}()

	sr := <-startedCh
	if sr.err != nil {
		return nil, fmt.Errorf("failed to start pw-loopback: %w", sr.err)
	}

	s := &pipewireSession{
		outputID:   outputID,
		outputName: outputName,
		pid:        sr.pid,
		stderr:     stderrBuf,
		waitCh:     waitCh,
		stopReqCh:  make(chan struct{}),
		doneCh:     make(chan error, 1),
	}

	// Confirm the virtual Audio/Source node appears in pw-dump.
	if err := s.waitForVirtualMic(ctx); err != nil {
		_ = s.stopProcess()
		return nil, err
	}

	go s.monitor(ctx)
	return s, nil
}

type pipewireSession struct {
	outputID   string
	outputName string
	pid        int
	stderr     *boundedSyncBuffer
	waitCh     <-chan error

	stopOnce  sync.Once
	stopReqCh chan struct{}
	doneOnce  sync.Once
	doneCh    chan error
}

func (s *pipewireSession) MicName() string {
	return VirtualMicDescription
}

func (s *pipewireSession) StopMessage() string {
	return "Stopped. Virtual microphone removed."
}

func (s *pipewireSession) Warnings() <-chan string {
	return nil
}

func (s *pipewireSession) Done() <-chan error {
	return s.doneCh
}

func (s *pipewireSession) finish(err error) {
	s.doneOnce.Do(func() {
		if err != nil {
			s.doneCh <- err
		}
		close(s.doneCh)
	})
}

func (s *pipewireSession) waitForVirtualMic(ctx context.Context) error {
	deadline := time.NewTimer(4 * time.Second)
	defer deadline.Stop()
	ticker := time.NewTicker(100 * time.Millisecond)
	defer ticker.Stop()

	for {
		raw, err := runPWDump(ctx)
		if err == nil {
			if ready, rerr := HasVirtualMicSource(raw); rerr == nil && ready {
				return nil
			}
		}

		select {
		case <-ctx.Done():
			return ctx.Err()
		case werr := <-s.waitCh:
			msg := strings.TrimSpace(s.stderr.String())
			if msg != "" {
				return fmt.Errorf("pw-loopback exited during startup: %s", msg)
			}
			if werr != nil {
				return fmt.Errorf("pw-loopback exited during startup: %w", werr)
			}
			return errors.New("pw-loopback exited unexpectedly during startup")
		case <-deadline.C:
			msg := strings.TrimSpace(s.stderr.String())
			if msg != "" {
				return fmt.Errorf("timed out waiting for virtual mic %q: %s", VirtualMicNodeName, msg)
			}
			return fmt.Errorf("timed out waiting for virtual mic %q to appear in PipeWire", VirtualMicNodeName)
		case <-ticker.C:
		}
	}
}

func (s *pipewireSession) monitor(ctx context.Context) {
	ticker := time.NewTicker(2 * time.Second)
	defer ticker.Stop()

	for {
		select {
		case <-s.stopReqCh:
			return
		case <-ctx.Done():
			_ = s.stopProcess()
			s.finish(nil)
			return
		case werr := <-s.waitCh:
			// Check if Stop() requested shutdown concurrently.
			select {
			case <-s.stopReqCh:
				return
			default:
			}
			_ = confirmVirtualMicGone()
			msg := strings.TrimSpace(s.stderr.String())
			if msg != "" {
				s.finish(fmt.Errorf("pw-loopback stopped unexpectedly: %s", msg))
				return
			}
			if werr != nil {
				s.finish(fmt.Errorf("pw-loopback stopped unexpectedly: %w", werr))
				return
			}
			s.finish(errors.New("pw-loopback stopped unexpectedly"))
			return
		case <-ticker.C:
			raw, err := runPWDump(ctx)
			if err != nil {
				continue
			}
			sinks, err := ParsePWDumpSinks(raw)
			if err != nil {
				continue
			}
			stillPresent := false
			for _, sink := range sinks {
				if sink.ID == s.outputID {
					stillPresent = true
					break
				}
			}
			if !stillPresent {
				_ = s.stopProcess()
				s.finish(fmt.Errorf("output device %q was disconnected", s.outputName))
				return
			}
		}
	}
}

func (s *pipewireSession) Stop() error {
	var err error
	s.stopOnce.Do(func() {
		close(s.stopReqCh)
		err = s.stopProcess()
		s.finish(nil)
	})
	return err
}

func (s *pipewireSession) stopProcess() error {
	if s.pid <= 0 {
		return nil
	}

	// Send SIGTERM to both process group and direct PID.
	_ = syscall.Kill(-s.pid, syscall.SIGTERM)
	_ = syscall.Kill(s.pid, syscall.SIGTERM)

	timer := time.NewTimer(2 * time.Second)
	defer timer.Stop()

	select {
	case <-s.waitCh:
	case <-timer.C:
		_ = syscall.Kill(-s.pid, syscall.SIGKILL)
		_ = syscall.Kill(s.pid, syscall.SIGKILL)
		<-s.waitCh
	}

	return confirmVirtualMicGone()
}

func confirmVirtualMicGone() error {
	deadline := time.Now().Add(1500 * time.Millisecond)
	for {
		raw, err := runPWDump(context.Background())
		if err != nil {
			// If PipeWire itself is down, node cannot remain.
			return nil
		}
		exists, err := HasVirtualMic(raw)
		if err == nil && !exists {
			return nil
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("virtual mic node %q still present after stopping pw-loopback", VirtualMicNodeName)
		}
		time.Sleep(100 * time.Millisecond)
	}
}

type boundedSyncBuffer struct {
	mu       sync.Mutex
	buf      bytes.Buffer
	maxBytes int
}

func (b *boundedSyncBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.buf.Len()+len(p) > b.maxBytes {
		keep := b.maxBytes - len(p)
		if keep <= 0 {
			b.buf.Reset()
			if len(p) > b.maxBytes {
				b.buf.Write(p[len(p)-b.maxBytes:])
				return len(p), nil
			}
		} else {
			cur := b.buf.Bytes()
			b.buf.Reset()
			b.buf.Write(cur[len(cur)-keep:])
		}
	}
	return b.buf.Write(p)
}

func (b *boundedSyncBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}
