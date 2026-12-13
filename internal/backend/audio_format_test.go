package backend

import (
	"math"
	"testing"
)

func TestAudioFormat_RoundTripPCM16AndPCM24AndFloat32(t *testing.T) {
	stereo := []float32{0.5, -0.5, -0.25, 0.75}

	for _, tc := range []struct {
		name string
		fmt  SampleFormat
		tol  float64
	}{
		{
			name: "float32 stereo",
			fmt:  SampleFormat{SampleRate: 48000, Channels: 2, BitsPerSample: 32, ValidBits: 32, IsFloat: true},
			tol:  1e-6,
		},
		{
			name: "pcm16 stereo",
			fmt:  SampleFormat{SampleRate: 48000, Channels: 2, BitsPerSample: 16, ValidBits: 16},
			tol:  1e-4,
		},
		{
			name: "pcm24 packed stereo",
			fmt:  SampleFormat{SampleRate: 48000, Channels: 2, BitsPerSample: 24, ValidBits: 24},
			tol:  1e-6,
		},
		{
			name: "pcm24 in 32-bit container",
			fmt:  SampleFormat{SampleRate: 48000, Channels: 2, BitsPerSample: 32, ValidBits: 24},
			tol:  1e-6,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			raw := make([]byte, 2*tc.fmt.BytesPerFrame())
			if n := EncodeFromStereoFloat32(stereo, tc.fmt, raw); n != 2 {
				t.Fatalf("Encode returned %d frames, want 2", n)
			}
			out := make([]float32, 4)
			if n := DecodeToStereoFloat32(raw, tc.fmt, out); n != 2 {
				t.Fatalf("Decode returned %d frames, want 2", n)
			}
			for i := range stereo {
				if diff := math.Abs(float64(out[i] - stereo[i])); diff > tc.tol {
					t.Errorf("sample[%d] = %v, want %v (diff %v > %v)", i, out[i], stereo[i], diff, tc.tol)
				}
			}
		})
	}
}

func TestAudioFormat_MonoAndResample(t *testing.T) {
	monoFmt := SampleFormat{SampleRate: 44100, Channels: 1, BitsPerSample: 16, ValidBits: 16}
	raw := make([]byte, 2*monoFmt.BytesPerFrame())
	// Encode stereo (0.5, -0.5) -> mono 0.0, and (0.5, 0.5) -> mono 0.5
	EncodeFromStereoFloat32([]float32{0.5, -0.5, 0.5, 0.5}, monoFmt, raw)
	decoded := make([]float32, 4)
	DecodeToStereoFloat32(raw, monoFmt, decoded)
	if math.Abs(float64(decoded[0])) > 1e-4 || math.Abs(float64(decoded[1])) > 1e-4 {
		t.Fatalf("expected ~0 mono downmix, got %v, %v", decoded[0], decoded[1])
	}
	if math.Abs(float64(decoded[2]-0.5)) > 1e-4 || math.Abs(float64(decoded[3]-0.5)) > 1e-4 {
		t.Fatalf("expected ~0.5 mono duplicated to stereo, got %v, %v", decoded[2], decoded[3])
	}

	in := make([]float32, 441*2)
	for i := 0; i < 441; i++ {
		in[i*2] = float32(i) / 441.0
		in[i*2+1] = -float32(i) / 441.0
	}
	res := ResampleStereoLinear(in, 44100, 48000)
	if len(res)/2 != 480 {
		t.Fatalf("resampled frame count = %d, want 480", len(res)/2)
	}
}
