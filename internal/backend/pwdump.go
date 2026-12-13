package backend

import (
	"encoding/json"
	"fmt"
	"sort"
	"strings"
)

const (
	// VirtualMicNodeName is the PipeWire node.name of the created Audio/Source.
	VirtualMicNodeName = "desktop_audio_mic"
	// VirtualMicDescription is the human-readable PipeWire node.description.
	VirtualMicDescription = "Desktop Audio Mic"
)

type pwObject struct {
	ID       uint32            `json:"id"`
	Type     string            `json:"type"`
	Props    map[string]any    `json:"props"`
	Metadata []pwMetadataEntry `json:"metadata"`
	Info     *pwNodeInfo       `json:"info"`
}

type pwNodeInfo struct {
	Props map[string]any `json:"props"`
}

type pwMetadataEntry struct {
	Subject uint32          `json:"subject"`
	Key     string          `json:"key"`
	Type    string          `json:"type"`
	Value   json.RawMessage `json:"value"`
}

func propString(props map[string]any, key string) string {
	if props == nil {
		return ""
	}
	v, ok := props[key]
	if !ok || v == nil {
		return ""
	}
	s, ok := v.(string)
	if ok {
		return s
	}
	return fmt.Sprint(v)
}

func parseMetadataTargetName(raw json.RawMessage) string {
	if len(raw) == 0 {
		return ""
	}
	var obj struct {
		Name string `json:"name"`
	}
	if err := json.Unmarshal(raw, &obj); err == nil && obj.Name != "" {
		return obj.Name
	}
	var encoded string
	if err := json.Unmarshal(raw, &encoded); err == nil && encoded != "" {
		if err := json.Unmarshal([]byte(encoded), &obj); err == nil {
			return obj.Name
		}
	}
	return ""
}

func findDefaultSinkName(objects []pwObject) string {
	var configured string
	for _, obj := range objects {
		if obj.Type != "PipeWire:Interface:Metadata" {
			continue
		}
		if propString(obj.Props, "metadata.name") != "default" {
			continue
		}
		for _, entry := range obj.Metadata {
			switch entry.Key {
			case "default.audio.sink":
				if name := parseMetadataTargetName(entry.Value); name != "" {
					return name
				}
			case "default.configured.audio.sink":
				if name := parseMetadataTargetName(entry.Value); name != "" {
					configured = name
				}
			}
		}
	}
	return configured
}

// ParsePWDumpSinks parses the JSON output of `pw-dump` and returns all active
// PipeWire Audio/Sink nodes, excluding any defensive match for desktop_audio_mic,
// with the default sink marked.
func ParsePWDumpSinks(data []byte) ([]Output, error) {
	var objects []pwObject
	if err := json.Unmarshal(data, &objects); err != nil {
		return nil, fmt.Errorf("parse pw-dump JSON: %w", err)
	}

	defaultSink := findDefaultSinkName(objects)
	var outputs []Output
	seen := make(map[string]struct{})

	for _, obj := range objects {
		if obj.Type != "PipeWire:Interface:Node" || obj.Info == nil {
			continue
		}
		props := obj.Info.Props
		if propString(props, "media.class") != "Audio/Sink" {
			continue
		}
		nodeName := propString(props, "node.name")
		if nodeName == "" || nodeName == VirtualMicNodeName {
			continue
		}
		if _, dup := seen[nodeName]; dup {
			continue
		}
		seen[nodeName] = struct{}{}

		displayName := propString(props, "node.description")
		if displayName == "" {
			displayName = propString(props, "node.nick")
		}
		if displayName == "" {
			displayName = nodeName
		}

		outputs = append(outputs, Output{
			ID:        nodeName,
			Name:      displayName,
			IsDefault: nodeName == defaultSink,
		})
	}

	sort.Slice(outputs, func(i, j int) bool {
		li := strings.ToLower(outputs[i].Name)
		lj := strings.ToLower(outputs[j].Name)
		if li != lj {
			return li < lj
		}
		return outputs[i].ID < outputs[j].ID
	})

	return outputs, nil
}

// HasVirtualMic reports whether any PipeWire node named desktop_audio_mic exists.
func HasVirtualMic(data []byte) (bool, error) {
	var objects []pwObject
	if err := json.Unmarshal(data, &objects); err != nil {
		return false, fmt.Errorf("parse pw-dump JSON: %w", err)
	}
	for _, obj := range objects {
		if obj.Type != "PipeWire:Interface:Node" || obj.Info == nil {
			continue
		}
		if propString(obj.Info.Props, "node.name") == VirtualMicNodeName {
			return true, nil
		}
	}
	return false, nil
}

// HasVirtualMicSource reports whether an Audio/Source node named desktop_audio_mic exists.
func HasVirtualMicSource(data []byte) (bool, error) {
	var objects []pwObject
	if err := json.Unmarshal(data, &objects); err != nil {
		return false, fmt.Errorf("parse pw-dump JSON: %w", err)
	}
	for _, obj := range objects {
		if obj.Type != "PipeWire:Interface:Node" || obj.Info == nil {
			continue
		}
		props := obj.Info.Props
		if propString(props, "node.name") == VirtualMicNodeName &&
			propString(props, "media.class") == "Audio/Source" {
			return true, nil
		}
	}
	return false, nil
}

// BuildLoopbackArgs constructs the argv slice for `pw-loopback` without a shell.
// Properties are serialized as JSON objects so sink names containing spaces,
// quotes, or backslashes are escaped safely.
func BuildLoopbackArgs(targetSinkName string) ([]string, error) {
	if targetSinkName == "" {
		return nil, fmt.Errorf("target sink name cannot be empty")
	}
	captureProps := struct {
		TargetObject      string `json:"target.object"`
		StreamCaptureSink bool   `json:"stream.capture.sink"`
		NodePassive       bool   `json:"node.passive"`
	}{
		TargetObject:      targetSinkName,
		StreamCaptureSink: true,
		NodePassive:       true,
	}
	playbackProps := struct {
		MediaClass      string `json:"media.class"`
		NodeName        string `json:"node.name"`
		NodeDescription string `json:"node.description"`
	}{
		MediaClass:      "Audio/Source",
		NodeName:        VirtualMicNodeName,
		NodeDescription: VirtualMicDescription,
	}

	capJSON, err := json.Marshal(captureProps)
	if err != nil {
		return nil, fmt.Errorf("marshal capture props: %w", err)
	}
	playJSON, err := json.Marshal(playbackProps)
	if err != nil {
		return nil, fmt.Errorf("marshal playback props: %w", err)
	}

	return []string{
		"--channels", "2",
		"--channel-map", "[ FL, FR ]",
		"--capture-props", string(capJSON),
		"--playback-props", string(playJSON),
	}, nil
}
