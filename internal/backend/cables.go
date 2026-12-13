package backend

import (
	"fmt"
	"strings"
)

// VirtualCableNamePatterns is a pipe-separated list of case-insensitive
// friendly-name substrings used to auto-detect virtual audio cable render
// endpoints on Windows and exclude them from the capture source menu.
const VirtualCableNamePatterns = "cable input|hi-fi cable|virtual audio cable|voicemeeter input|voicemeeter aux input|voicemeeter vaio3 input"

// VirtualCableSetupMessage explains how to install a virtual audio cable on Windows.
const VirtualCableSetupMessage = "No virtual audio cable found. Install VB-Audio Virtual Cable (https://vb-audio.com/Cable/) and try again; no administrator rights are required to run this tool."

func cablePatterns() []string {
	raw := strings.Split(VirtualCableNamePatterns, "|")
	out := make([]string, 0, len(raw))
	for _, p := range raw {
		p = strings.TrimSpace(strings.ToLower(p))
		if p != "" {
			out = append(out, p)
		}
	}
	return out
}

// IsVirtualCable reports whether a render device friendly name matches a known
// third-party virtual audio cable.
func IsVirtualCable(friendlyName string) bool {
	lower := strings.ToLower(friendlyName)
	for _, pat := range cablePatterns() {
		if strings.Contains(lower, pat) {
			return true
		}
	}
	return false
}

// DetectCables returns all render endpoints that match a known virtual audio cable.
func DetectCables(outputs []Output) []Output {
	var cables []Output
	for _, out := range outputs {
		if IsVirtualCable(out.Name) {
			cables = append(cables, Output{
				ID:        out.ID,
				Name:      out.Name,
				IsDefault: false,
			})
		}
	}
	return cables
}

// ExcludeCables filters out virtual audio cables from the selectable output list
// to prevent routing a cable back into itself.
func ExcludeCables(outputs []Output) []Output {
	filtered := make([]Output, 0, len(outputs))
	for _, out := range outputs {
		if !IsVirtualCable(out.Name) {
			filtered = append(filtered, out)
		}
	}
	return filtered
}

// ValidateSourceAndDestination ensures the capture output and destination cable
// are distinct and that the source itself is not a virtual cable.
func ValidateSourceAndDestination(source, dest Output) error {
	if source.ID == "" {
		return fmt.Errorf("source output device ID is empty")
	}
	if dest.ID == "" {
		return fmt.Errorf("destination virtual cable ID is empty")
	}
	if source.ID == dest.ID {
		return fmt.Errorf("cannot route %q into itself: source and destination must be different devices", source.Name)
	}
	if IsVirtualCable(source.Name) {
		return fmt.Errorf("cannot share virtual cable %q as the source output", source.Name)
	}
	return nil
}

// ResolvePairedMicName finds the real Windows recording endpoint name paired with
// the chosen virtual cable render endpoint.
func ResolvePairedMicName(destRenderName string, captureEndpointNames []string) string {
	// Derive the expected output/recording name by replacing "Input" with "Output"
	// (e.g. "CABLE Input (VB-Audio Virtual Cable)" -> "CABLE Output (VB-Audio Virtual Cable)").
	expected := replaceCaseInsensitiveLast(destRenderName, "Input", "Output")
	expectedLower := strings.ToLower(expected)

	for _, name := range captureEndpointNames {
		if strings.ToLower(name) == expectedLower {
			return name
		}
	}

	// Fuzzy match: look for a capture endpoint sharing the same parenthetical driver tag
	// or a known virtual cable recording keyword.
	if idx := strings.Index(destRenderName, "("); idx >= 0 {
		suffix := strings.ToLower(strings.TrimSpace(destRenderName[idx:]))
		for _, name := range captureEndpointNames {
			if strings.Contains(strings.ToLower(name), suffix) {
				return name
			}
		}
	}

	for _, pat := range []string{"cable output", "hi-fi cable output", "virtual audio cable", "voicemeeter out"} {
		for _, name := range captureEndpointNames {
			if strings.Contains(strings.ToLower(name), pat) {
				return name
			}
		}
	}

	if expected != destRenderName {
		return expected
	}
	return destRenderName + " (recording endpoint)"
}

func replaceCaseInsensitiveLast(s, oldSub, newSub string) string {
	lowerS := strings.ToLower(s)
	lowerOld := strings.ToLower(oldSub)
	idx := strings.LastIndex(lowerS, lowerOld)
	if idx < 0 {
		return s
	}
	return s[:idx] + newSub + s[idx+len(oldSub):]
}
