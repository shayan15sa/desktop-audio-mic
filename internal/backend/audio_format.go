package backend

import (
	"encoding/binary"
	"math"
)

// SampleFormat describes a linear PCM or IEEE float audio stream format.
type SampleFormat struct {
	SampleRate    uint32
	Channels      uint16
	BitsPerSample uint16
	ValidBits     uint16
	IsFloat       bool
}

// BytesPerFrame returns the byte size of one interleaved frame across all channels.
func (f SampleFormat) BytesPerFrame() int {
	return int(f.Channels) * (int(f.BitsPerSample) / 8)
}

func clampFloat32(v float32) float32 {
	if v > 1.0 {
		return 1.0
	}
	if v < -1.0 {
		return -1.0
	}
	return v
}

func readSampleAsFloat32(b []byte, bits, validBits uint16, isFloat bool) float32 {
	switch {
	case isFloat && bits == 32:
		return math.Float32frombits(binary.LittleEndian.Uint32(b))
	case !isFloat && bits == 16:
		s := int16(binary.LittleEndian.Uint16(b))
		return float32(s) / 32768.0
	case !isFloat && bits == 24:
		// 24-bit signed little-endian packed in 3 bytes.
		v := int32(b[0]) | int32(b[1])<<8 | int32(int8(b[2]))<<16
		return float32(v) / 8388608.0
	case !isFloat && bits == 32:
		s := int32(binary.LittleEndian.Uint32(b))
		if validBits == 24 {
			// 24-in-32 container is left-justified in the high 24 bits.
			return float32(s>>8) / 8388608.0
		}
		return float32(float64(s) / 2147483648.0)
	default:
		return 0
	}
}

func writeSampleFromFloat32(v float32, b []byte, bits, validBits uint16, isFloat bool) {
	v = clampFloat32(v)
	switch {
	case isFloat && bits == 32:
		binary.LittleEndian.PutUint32(b, math.Float32bits(v))
	case !isFloat && bits == 16:
		scaled := int32(math.Round(float64(v) * 32767.0))
		if scaled > 32767 {
			scaled = 32767
		} else if scaled < -32768 {
			scaled = -32768
		}
		binary.LittleEndian.PutUint16(b, uint16(int16(scaled)))
	case !isFloat && bits == 24:
		scaled := int32(math.Round(float64(v) * 8388607.0))
		if scaled > 8388607 {
			scaled = 8388607
		} else if scaled < -8388608 {
			scaled = -8388608
		}
		b[0] = byte(scaled)
		b[1] = byte(scaled >> 8)
		b[2] = byte(scaled >> 16)
	case !isFloat && bits == 32:
		if validBits == 24 {
			scaled := int32(math.Round(float64(v) * 8388607.0))
			if scaled > 8388607 {
				scaled = 8388607
			} else if scaled < -8388608 {
				scaled = -8388608
			}
			binary.LittleEndian.PutUint32(b, uint32(scaled<<8))
		} else {
			scaled := int64(math.Round(float64(v) * 2147483647.0))
			if scaled > 2147483647 {
				scaled = 2147483647
			} else if scaled < -2147483648 {
				scaled = -2147483648
			}
			binary.LittleEndian.PutUint32(b, uint32(int32(scaled)))
		}
	}
}

// DecodeToStereoFloat32 decodes src bytes in fmt into interleaved stereo float32
// frames in dst (len(dst) must be >= frames*2). Returns the number of decoded frames.
func DecodeToStereoFloat32(src []byte, fmt SampleFormat, dst []float32) int {
	bpf := fmt.BytesPerFrame()
	if bpf <= 0 || fmt.Channels == 0 {
		return 0
	}
	frames := len(src) / bpf
	if maxFrames := len(dst) / 2; frames > maxFrames {
		frames = maxFrames
	}
	bytesPerSample := int(fmt.BitsPerSample) / 8

	for i := 0; i < frames; i++ {
		base := i * bpf
		l := readSampleAsFloat32(src[base:], fmt.BitsPerSample, fmt.ValidBits, fmt.IsFloat)
		r := l
		if fmt.Channels >= 2 {
			r = readSampleAsFloat32(src[base+bytesPerSample:], fmt.BitsPerSample, fmt.ValidBits, fmt.IsFloat)
		}
		dst[i*2] = l
		dst[i*2+1] = r
	}
	return frames
}

// EncodeFromStereoFloat32 encodes interleaved stereo float32 frames from src
// into dst bytes formatted as fmt. Returns the number of encoded frames.
func EncodeFromStereoFloat32(src []float32, fmt SampleFormat, dst []byte) int {
	bpf := fmt.BytesPerFrame()
	if bpf <= 0 || fmt.Channels == 0 {
		return 0
	}
	frames := len(src) / 2
	if maxFrames := len(dst) / bpf; frames > maxFrames {
		frames = maxFrames
	}
	bytesPerSample := int(fmt.BitsPerSample) / 8

	for i := 0; i < frames; i++ {
		l := src[i*2]
		r := src[i*2+1]
		base := i * bpf
		if fmt.Channels == 1 {
			mono := (l + r) * 0.5
			writeSampleFromFloat32(mono, dst[base:], fmt.BitsPerSample, fmt.ValidBits, fmt.IsFloat)
			continue
		}
		writeSampleFromFloat32(l, dst[base:], fmt.BitsPerSample, fmt.ValidBits, fmt.IsFloat)
		writeSampleFromFloat32(r, dst[base+bytesPerSample:], fmt.BitsPerSample, fmt.ValidBits, fmt.IsFloat)
		for ch := 2; ch < int(fmt.Channels); ch++ {
			clear(dst[base+ch*bytesPerSample : base+(ch+1)*bytesPerSample])
		}
	}
	return frames
}

// ResampleStereoLinear resamples interleaved stereo float32 frames from srcRate to dstRate.
// Used only as a fallback if WASAPI AUTOCONVERTPCM is unavailable on an endpoint.
func ResampleStereoLinear(src []float32, srcRate, dstRate uint32) []float32 {
	inFrames := len(src) / 2
	if inFrames == 0 || srcRate == 0 || dstRate == 0 || srcRate == dstRate {
		out := make([]float32, len(src))
		copy(out, src)
		return out
	}
	outFrames := int(math.Round(float64(inFrames) * float64(dstRate) / float64(srcRate)))
	if outFrames <= 0 {
		return nil
	}
	out := make([]float32, outFrames*2)
	ratio := float64(srcRate) / float64(dstRate)
	for i := 0; i < outFrames; i++ {
		pos := float64(i) * ratio
		idx := int(pos)
		frac := float32(pos - float64(idx))
		if idx >= inFrames-1 {
			idx = inFrames - 1
			frac = 0
		}
		next := idx + 1
		if next >= inFrames {
			next = idx
		}
		out[i*2] = src[idx*2]*(1-frac) + src[next*2]*frac
		out[i*2+1] = src[idx*2+1]*(1-frac) + src[next*2+1]*frac
	}
	return out
}
