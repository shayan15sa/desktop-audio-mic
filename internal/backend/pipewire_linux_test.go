//go:build linux

package backend

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func writeExec(t *testing.T, dir, name, script string) {
	t.Helper()
	p := filepath.Join(dir, name)
	if err := os.WriteFile(p, []byte(script), 0o755); err != nil {
		t.Fatalf("write %s: %v", name, err)
	}
}

func TestPipeWireBackend_MissingTools(t *testing.T) {
	t.Setenv("XDG_RUNTIME_DIR", t.TempDir())
	t.Setenv("PATH", t.TempDir())

	b := New()
	if closer, ok := b.(interface{ Close() error }); ok {
		defer closer.Close()
	}
	err := b.CheckPrerequisites()
	if err == nil || !strings.Contains(err.Error(), "pw-dump") || !strings.Contains(err.Error(), "pipewire-") {
		t.Fatalf("expected missing pw-dump error with package hint, got: %v", err)
	}
}

func TestPipeWireBackend_SingleInstanceAndExistingMic(t *testing.T) {
	binDir := t.TempDir()
	runtimeDir := t.TempDir()
	t.Setenv("XDG_RUNTIME_DIR", runtimeDir)
	t.Setenv("PATH", binDir+":/bin:/usr/bin")

	existingJSON := `[{"id":1,"type":"PipeWire:Interface:Node","info":{"props":{"media.class":"Audio/Source","node.name":"desktop_audio_mic"}}}]`
	writeExec(t, binDir, "pw-dump", "#!/bin/sh\ncat <<'EOF'\n"+existingJSON+"\nEOF\n")
	writeExec(t, binDir, "pw-loopback", "#!/bin/sh\nsleep 30\n")

	b1 := New()
	if closer, ok := b1.(interface{ Close() error }); ok {
		defer closer.Close()
	}
	err := b1.CheckPrerequisites()
	if err == nil || !strings.Contains(err.Error(), "already exists") {
		t.Fatalf("expected existing desktop_audio_mic error, got: %v", err)
	}

	// b1 holds the flock; b2 must fail with single-instance error.
	b2 := New()
	if closer, ok := b2.(interface{ Close() error }); ok {
		defer closer.Close()
	}
	err2 := b2.CheckPrerequisites()
	if err2 == nil || !strings.Contains(err2.Error(), "already running") {
		t.Fatalf("expected single-instance error, got: %v", err2)
	}
}

func TestPipeWireBackend_StartStopLifecycle(t *testing.T) {
	binDir := t.TempDir()
	runtimeDir := t.TempDir()
	stateFile := filepath.Join(runtimeDir, "loopback_active")
	t.Setenv("XDG_RUNTIME_DIR", runtimeDir)
	t.Setenv("PATH", binDir+":/bin:/usr/bin")

	baseJSON := `[{"id":1,"type":"PipeWire:Interface:Metadata","props":{"metadata.name":"default"},"metadata":[{"subject":0,"key":"default.audio.sink","value":{"name":"sink_1"}}]},{"id":2,"type":"PipeWire:Interface:Node","info":{"props":{"media.class":"Audio/Sink","node.name":"sink_1","node.description":"Test Speaker"}}}]`
	activeJSON := `[{"id":1,"type":"PipeWire:Interface:Metadata","props":{"metadata.name":"default"},"metadata":[{"subject":0,"key":"default.audio.sink","value":{"name":"sink_1"}}]},{"id":2,"type":"PipeWire:Interface:Node","info":{"props":{"media.class":"Audio/Sink","node.name":"sink_1","node.description":"Test Speaker"}}},{"id":3,"type":"PipeWire:Interface:Node","info":{"props":{"media.class":"Audio/Source","node.name":"desktop_audio_mic","node.description":"Desktop Audio Mic"}}}]`

	writeExec(t, binDir, "pw-dump", "#!/bin/sh\nif [ -f '"+stateFile+"' ]; then\n  printf '%s' '"+activeJSON+"'\nelse\n  printf '%s' '"+baseJSON+"'\nfi\n")
	writeExec(t, binDir, "pw-loopback", "#!/bin/sh\ntouch '"+stateFile+"'\ncleanup() { rm -f '"+stateFile+"'; exit 0; }\ntrap cleanup TERM INT\nwhile true; do sleep 0.1; done\n")

	b := New()
	if closer, ok := b.(interface{ Close() error }); ok {
		defer closer.Close()
	}
	if err := b.CheckPrerequisites(); err != nil {
		t.Fatalf("CheckPrerequisites failed: %v", err)
	}
	outputs, err := b.ListOutputs()
	if err != nil || len(outputs) != 1 || !outputs[0].IsDefault {
		t.Fatalf("ListOutputs = (%+v, %v), want 1 default sink", outputs, err)
	}

	sess, err := b.Start(context.Background(), "sink_1")
	if err != nil {
		t.Fatalf("Start failed: %v", err)
	}
	if sess.MicName() != "Desktop Audio Mic" {
		t.Fatalf("MicName = %q, want Desktop Audio Mic", sess.MicName())
	}

	if err := sess.Stop(); err != nil {
		t.Fatalf("Stop failed: %v", err)
	}
	// Stop must be idempotent.
	if err := sess.Stop(); err != nil {
		t.Fatalf("second Stop failed: %v", err)
	}

	select {
	case serr := <-sess.Done():
		if serr != nil {
			t.Fatalf("unexpected error on Done: %v", serr)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("Done channel did not close after Stop")
	}
}
