package cli

import (
	"bufio"
	"bytes"
	"strings"
	"testing"

	"github.com/shayan15sa/desktop-audio-mic/internal/backend"
)

func sampleOutputs() []backend.Output {
	return []backend.Output{
		{ID: "alsa_1", Name: "Built-in Audio Analog Stereo", IsDefault: true},
		{ID: "hdmi_1", Name: "HDMI / DisplayPort 1"},
		{ID: "sony_1", Name: "Sony WH-1000XM4"},
	}
}

func TestRenderMenu(t *testing.T) {
	got := RenderMenu("Which output do you want to share?", sampleOutputs())
	want := "Which output do you want to share?\n\n" +
		"  1) Built-in Audio Analog Stereo   (default)\n" +
		"  2) HDMI / DisplayPort 1\n" +
		"  3) Sony WH-1000XM4\n\n"
	if got != want {
		t.Fatalf("RenderMenu mismatch:\ngot:\n%q\nwant:\n%q", got, want)
	}
}

func TestPromptChoice_DefaultOnEnter(t *testing.T) {
	in := bufio.NewReader(strings.NewReader("\n"))
	var out bytes.Buffer
	got, ok, err := PromptChoice(in, &out, "Which output do you want to share?", sampleOutputs())
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !ok {
		t.Fatal("expected ok=true")
	}
	if got.ID != "alsa_1" {
		t.Fatalf("expected default alsa_1, got %q", got.ID)
	}
	if !strings.Contains(out.String(), "Enter number [1]: ") {
		t.Fatalf("expected prompt with [1], got %q", out.String())
	}
}

func TestPromptChoice_NumericSelection(t *testing.T) {
	in := bufio.NewReader(strings.NewReader("3\n"))
	var out bytes.Buffer
	got, ok, err := PromptChoice(in, &out, "Which output do you want to share?", sampleOutputs())
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !ok || got.ID != "sony_1" {
		t.Fatalf("got=(%v, %v), want sony_1", got, ok)
	}
}

func TestPromptChoice_InvalidInputReprompts(t *testing.T) {
	in := bufio.NewReader(strings.NewReader("0\n4\nabc\n-1\n2\n"))
	var out bytes.Buffer
	got, ok, err := PromptChoice(in, &out, "Which output do you want to share?", sampleOutputs())
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !ok || got.ID != "hdmi_1" {
		t.Fatalf("got=(%v, %v), want hdmi_1", got, ok)
	}
	output := out.String()
	if strings.Count(output, "Invalid choice.") != 4 {
		t.Fatalf("expected 4 invalid-choice messages, got %d in:\n%s", strings.Count(output, "Invalid choice."), output)
	}
}

func TestPromptChoice_QuitAndEOF(t *testing.T) {
	for _, tc := range []struct {
		name  string
		input string
	}{
		{name: "lowercase q", input: "q\n"},
		{name: "uppercase Q", input: "Q\n"},
		{name: "EOF", input: ""},
		{name: "invalid then EOF", input: "99"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			in := bufio.NewReader(strings.NewReader(tc.input))
			var out bytes.Buffer
			_, ok, err := PromptChoice(in, &out, "Which output do you want to share?", sampleOutputs())
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if ok {
				t.Fatal("expected ok=false on quit/EOF")
			}
		})
	}
}

func TestPromptChoice_NoDefaultRequiresNumber(t *testing.T) {
	items := []backend.Output{
		{ID: "a", Name: "Device A"},
		{ID: "b", Name: "Device B"},
	}
	in := bufio.NewReader(strings.NewReader("\n2\n"))
	var out bytes.Buffer
	got, ok, err := PromptChoice(in, &out, "Which virtual cable?", items)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !ok || got.ID != "b" {
		t.Fatalf("got=(%v, %v), want b", got, ok)
	}
	if !strings.Contains(out.String(), "Invalid choice.") {
		t.Fatalf("expected reprompt on empty input without default, got %q", out.String())
	}
}
