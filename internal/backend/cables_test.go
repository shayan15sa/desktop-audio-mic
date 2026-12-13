package backend

import (
	"strings"
	"testing"
)

func TestCables_DetectionAndExclusion(t *testing.T) {
	devices := []Output{
		{ID: "{1}", Name: "Speakers (Realtek(R) Audio)", IsDefault: true},
		{ID: "{2}", Name: "CABLE Input (VB-Audio Virtual Cable)"},
		{ID: "{3}", Name: "Sony WH-1000XM4"},
		{ID: "{4}", Name: "VoiceMeeter Input (VB-Audio VoiceMeeter VAIO)"},
		{ID: "{5}", Name: "Hi-Fi Cable Input (VB-Audio Hi-Fi Cable)"},
		{ID: "{6}", Name: "Line 1 (Virtual Audio Cable)"},
	}

	cables := DetectCables(devices)
	if len(cables) != 4 {
		t.Fatalf("expected 4 cables, got %d: %+v", len(cables), cables)
	}
	for _, c := range cables {
		if c.IsDefault {
			t.Fatalf("detected cable %q should not carry IsDefault", c.Name)
		}
	}

	outputs := ExcludeCables(devices)
	if len(outputs) != 2 {
		t.Fatalf("expected 2 non-cable outputs, got %d: %+v", len(outputs), outputs)
	}
	if outputs[0].ID != "{1}" || outputs[1].ID != "{3}" {
		t.Fatalf("unexpected non-cable outputs: %+v", outputs)
	}
}

func TestCables_CaseInsensitiveMatching(t *testing.T) {
	for _, name := range []string{
		"cable input (vb-audio virtual cable)",
		"CABLE INPUT",
		"vb-audio HI-FI CABLE",
		"Virtual Audio Cable",
		"voicemeeter input",
	} {
		if !IsVirtualCable(name) {
			t.Errorf("IsVirtualCable(%q) = false, want true", name)
		}
	}
	for _, name := range []string{
		"Speakers (Realtek High Definition Audio)",
		"Headphones (Sony WH-1000XM4)",
		"NVIDIA High Definition Audio",
	} {
		if IsVirtualCable(name) {
			t.Errorf("IsVirtualCable(%q) = true, want false", name)
		}
	}
}

func TestCables_SameDeviceRejection(t *testing.T) {
	spk := Output{ID: "spk-1", Name: "Speakers"}
	cable := Output{ID: "cab-1", Name: "CABLE Input (VB-Audio Virtual Cable)"}

	if err := ValidateSourceAndDestination(spk, cable); err != nil {
		t.Fatalf("valid pair rejected: %v", err)
	}
	if err := ValidateSourceAndDestination(cable, cable); err == nil || !strings.Contains(err.Error(), "itself") {
		t.Fatalf("expected same-device error, got: %v", err)
	}
	cable2 := Output{ID: "cab-2", Name: "Hi-Fi Cable Input"}
	if err := ValidateSourceAndDestination(cable, cable2); err == nil {
		t.Fatal("expected rejection when source is a virtual cable")
	}
}

func TestCables_ResolvePairedMicName(t *testing.T) {
	captures := []string{
		"Microphone (Realtek(R) Audio)",
		"CABLE Output (VB-Audio Virtual Cable)",
	}
	got := ResolvePairedMicName("CABLE Input (VB-Audio Virtual Cable)", captures)
	if got != "CABLE Output (VB-Audio Virtual Cable)" {
		t.Fatalf("got %q, want exact capture endpoint name", got)
	}

	// Fallback when capture endpoint isn't present in list.
	gotFallback := ResolvePairedMicName("CABLE Input (VB-Audio Virtual Cable)", []string{"Microphone"})
	if gotFallback != "CABLE Output (VB-Audio Virtual Cable)" {
		t.Fatalf("fallback got %q, want CABLE Output (VB-Audio Virtual Cable)", gotFallback)
	}
}
