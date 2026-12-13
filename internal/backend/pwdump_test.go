package backend

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

func loadFixture(t *testing.T, name string) []byte {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("testdata", name))
	if err != nil {
		t.Fatalf("read fixture %s: %v", name, err)
	}
	return data
}

func TestParsePWDumpSinks_BasicAndFallbacks(t *testing.T) {
	data := loadFixture(t, "pwdump_basic.json")
	sinks, err := ParsePWDumpSinks(data)
	if err != nil {
		t.Fatalf("ParsePWDumpSinks error: %v", err)
	}

	// Expect 4 sinks: built-in (description), fallback_only_sink (node.name),
	// HDMI (nick), Sony (description). alsa_input.pci_mic (Audio/Source) and
	// desktop_audio_mic (defensive filter) must be excluded.
	if len(sinks) != 4 {
		t.Fatalf("expected 4 sinks, got %d: %+v", len(sinks), sinks)
	}

	byID := make(map[string]Output)
	for _, s := range sinks {
		byID[s.ID] = s
	}

	if got := byID["alsa_output.pci_analog"]; got.Name != "Built-in Audio Analog Stereo" || !got.IsDefault {
		t.Fatalf("built-in sink mismatch: %+v", got)
	}
	if got := byID["alsa_output.hdmi"]; got.Name != "HDMI / DisplayPort 1" || got.IsDefault {
		t.Fatalf("hdmi sink mismatch (expected nick fallback, non-default): %+v", got)
	}
	if got := byID["fallback_only_sink"]; got.Name != "fallback_only_sink" || got.IsDefault {
		t.Fatalf("fallback_only_sink mismatch: %+v", got)
	}
	if got := byID["bluez_output.sony_wh1000xm4"]; got.Name != "Sony WH-1000XM4" || got.IsDefault {
		t.Fatalf("sony sink mismatch: %+v", got)
	}
	if _, ok := byID["desktop_audio_mic"]; ok {
		t.Fatal("desktop_audio_mic must be filtered from sink list")
	}

	// HasVirtualMic sees desktop_audio_mic (even though its media.class in basic fixture is Sink),
	// while HasVirtualMicSource requires media.class == Audio/Source.
	hasMic, err := HasVirtualMic(data)
	if err != nil || !hasMic {
		t.Fatalf("HasVirtualMic = (%v, %v), want (true, nil)", hasMic, err)
	}
	hasSource, err := HasVirtualMicSource(data)
	if err != nil || hasSource {
		t.Fatalf("HasVirtualMicSource = (%v, %v), want (false, nil)", hasSource, err)
	}
}

func TestParsePWDumpSinks_SpacesQuotesAndExistingMic(t *testing.T) {
	data := loadFixture(t, "pwdump_spaces_quotes_existing_mic.json")
	sinks, err := ParsePWDumpSinks(data)
	if err != nil {
		t.Fatalf("ParsePWDumpSinks error: %v", err)
	}
	if len(sinks) != 1 {
		t.Fatalf("expected 1 sink, got %d: %+v", len(sinks), sinks)
	}
	wantID := `sink with spaces and "quotes"`
	if sinks[0].ID != wantID {
		t.Fatalf("ID = %q, want %q", sinks[0].ID, wantID)
	}
	if !sinks[0].IsDefault {
		t.Fatal("expected fallback default.configured.audio.sink to mark sink as default")
	}

	hasMic, err := HasVirtualMic(data)
	if err != nil || !hasMic {
		t.Fatalf("HasVirtualMic = (%v, %v), want (true, nil)", hasMic, err)
	}
	hasSource, err := HasVirtualMicSource(data)
	if err != nil || !hasSource {
		t.Fatalf("HasVirtualMicSource = (%v, %v), want (true, nil)", hasSource, err)
	}
}

func TestBuildLoopbackArgs_EscapesSpacesAndQuotes(t *testing.T) {
	sinkName := `sink with spaces and "quotes" \ backslash`
	args, err := BuildLoopbackArgs(sinkName)
	if err != nil {
		t.Fatalf("BuildLoopbackArgs error: %v", err)
	}

	var capJSON, playJSON string
	for i := 0; i+1 < len(args); i++ {
		if args[i] == "--capture-props" {
			capJSON = args[i+1]
		}
		if args[i] == "--playback-props" {
			playJSON = args[i+1]
		}
	}
	if capJSON == "" || playJSON == "" {
		t.Fatalf("missing capture/playback props in args: %v", args)
	}

	var capParsed map[string]any
	if err := json.Unmarshal([]byte(capJSON), &capParsed); err != nil {
		t.Fatalf("capture-props invalid JSON %q: %v", capJSON, err)
	}
	if capParsed["target.object"] != sinkName {
		t.Fatalf("target.object round-trip = %q, want %q", capParsed["target.object"], sinkName)
	}
	if capParsed["stream.capture.sink"] != true || capParsed["node.passive"] != true {
		t.Fatalf("unexpected capture props: %+v", capParsed)
	}

	var playParsed map[string]any
	if err := json.Unmarshal([]byte(playJSON), &playParsed); err != nil {
		t.Fatalf("playback-props invalid JSON %q: %v", playJSON, err)
	}
	if playParsed["media.class"] != "Audio/Source" ||
		playParsed["node.name"] != VirtualMicNodeName ||
		playParsed["node.description"] != VirtualMicDescription {
		t.Fatalf("unexpected playback props: %+v", playParsed)
	}
}
