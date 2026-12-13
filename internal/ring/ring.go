package ring

import "sync/atomic"

// Channels is the fixed channel count (stereo FL/FR) stored in the ring buffer.
const Channels = 2

// Config configures a stereo float32 ring buffer with drift compensation.
type Config struct {
	// CapacityFrames is the total buffer capacity in stereo frames.
	CapacityFrames int
	// TargetFrames is the desired steady-state buffered latency in stereo frames.
	TargetFrames int
	// HighWaterFrames triggers gentle frame-dropping in Read when buffered frames exceed this threshold.
	HighWaterFrames int
}

// DefaultConfig returns a 200 ms capacity ring buffer targeting 40 ms latency
// with drift compensation kicking in above 60 ms.
func DefaultConfig(sampleRate int) Config {
	if sampleRate <= 0 {
		sampleRate = 48000
	}
	return Config{
		CapacityFrames:  sampleRate / 5,       // 200 ms
		TargetFrames:    (sampleRate * 2) / 50, // 40 ms
		HighWaterFrames: (sampleRate * 3) / 50, // 60 ms
	}
}

// Stats reports cumulative buffer events for diagnostics and testing.
type Stats struct {
	WrittenFrames        uint64
	ReadFrames           uint64
	UnderrunSilenceFrames uint64
	OverrunDroppedFrames uint64
	DriftDroppedFrames   uint64
}

// Buffer is a lock-free single-producer, single-consumer (SPSC) stereo float32 ring buffer.
// Write must be called by at most one producer goroutine at a time.
// Read must be called by at most one consumer goroutine at a time.
type Buffer struct {
	cfg Config
	buf []float32 // len == cfg.CapacityFrames * Channels

	writeIdx atomic.Uint64 // monotonic frame counter
	readIdx  atomic.Uint64 // monotonic frame counter

	underrunSilence atomic.Uint64
	overrunDropped  atomic.Uint64
	driftDropped    atomic.Uint64
}

// New creates a new stereo float32 ring buffer with the given configuration.
func New(cfg Config) *Buffer {
	if cfg.CapacityFrames <= 0 {
		cfg.CapacityFrames = 9600
	}
	if cfg.TargetFrames <= 0 || cfg.TargetFrames >= cfg.CapacityFrames {
		cfg.TargetFrames = cfg.CapacityFrames / 5
	}
	if cfg.HighWaterFrames <= cfg.TargetFrames || cfg.HighWaterFrames > cfg.CapacityFrames {
		cfg.HighWaterFrames = (cfg.CapacityFrames * 3) / 10
		if cfg.HighWaterFrames <= cfg.TargetFrames {
			cfg.HighWaterFrames = cfg.TargetFrames + 1
		}
		if cfg.HighWaterFrames > cfg.CapacityFrames {
			cfg.HighWaterFrames = cfg.CapacityFrames
		}
	}
	return &Buffer{
		cfg: cfg,
		buf: make([]float32, cfg.CapacityFrames*Channels),
	}
}

// CapacityFrames returns the ring buffer capacity in stereo frames.
func (b *Buffer) CapacityFrames() int {
	return b.cfg.CapacityFrames
}

// BufferedFrames returns the approximate number of stereo frames currently available to read.
func (b *Buffer) BufferedFrames() int {
	w := b.writeIdx.Load()
	r := b.readIdx.Load()
	if w <= r {
		return 0
	}
	diff := w - r
	if diff > uint64(b.cfg.CapacityFrames) {
		return b.cfg.CapacityFrames
	}
	return int(diff)
}

// Stats returns a snapshot of cumulative buffer counters.
func (b *Buffer) Stats() Stats {
	return Stats{
		WrittenFrames:         b.writeIdx.Load(),
		ReadFrames:            b.readIdx.Load(),
		UnderrunSilenceFrames: b.underrunSilence.Load(),
		OverrunDroppedFrames:  b.overrunDropped.Load(),
		DriftDroppedFrames:    b.driftDropped.Load(),
	}
}

// Write appends interleaved stereo float32 samples (len(samples) must be a multiple of 2).
// If the buffer does not have room for all frames, excess frames are dropped rather than
// overwriting unread audio. Returns the number of frames written.
func (b *Buffer) Write(samples []float32) int {
	frames := len(samples) / Channels
	if frames <= 0 {
		return 0
	}

	r := b.readIdx.Load()
	w := b.writeIdx.Load()
	used := int(w - r)
	if used < 0 {
		used = 0
	}
	free := b.cfg.CapacityFrames - used
	if free <= 0 {
		b.overrunDropped.Add(uint64(frames))
		return 0
	}
	toWrite := frames
	if toWrite > free {
		b.overrunDropped.Add(uint64(toWrite - free))
		toWrite = free
	}

	capF := b.cfg.CapacityFrames
	start := int(w % uint64(capF))
	first := capF - start
	if first > toWrite {
		first = toWrite
	}
	copy(b.buf[start*Channels:(start+first)*Channels], samples[:first*Channels])

	if rem := toWrite - first; rem > 0 {
		copy(b.buf[0:rem*Channels], samples[first*Channels:toWrite*Channels])
	}

	b.writeIdx.Store(w + uint64(toWrite))
	return toWrite
}

// Read reads len(dst)/Channels stereo frames into dst.
// On underrun, any missing trailing frames are filled with silence (0.0).
// If buffered latency exceeds HighWaterFrames, Read gently drops frames (or skips
// excess if far above target) to keep latency bounded without unbounded drift.
// Returns the number of frames copied from buffered audio (excluding silence fill).
func (b *Buffer) Read(dst []float32) int {
	reqFrames := len(dst) / Channels
	if reqFrames <= 0 {
		return 0
	}

	w := b.writeIdx.Load()
	r := b.readIdx.Load()
	avail := int(w - r)
	if avail < 0 {
		avail = 0
	}

	// Drift compensation: if producer clock is outrunning consumer clock,
	// drop frames gently so latency stays within [TargetFrames, HighWaterFrames].
	dropped := 0
	if avail > b.cfg.HighWaterFrames {
		excess := avail - b.cfg.TargetFrames
		// Normal gentle drift rate: drop up to 1 frame per 16 requested frames (~6% max),
		// or catch up faster if buffer is nearly full.
		maxDrop := reqFrames / 16
		if maxDrop < 1 {
			maxDrop = 1
		}
		if avail > (b.cfg.CapacityFrames*3)/4 {
			maxDrop = excess
		}
		if excess > maxDrop {
			excess = maxDrop
		}
		if avail-excess >= reqFrames {
			dropped = excess
		} else if avail > reqFrames {
			dropped = avail - reqFrames
		}
	}

	if dropped > 0 {
		// Copy while evenly skipping `dropped` frames across the consumed span
		// to minimize audible glitches.
		span := reqFrames + dropped
		capF := b.cfg.CapacityFrames
		srcPos := r
		outIdx := 0
		acc := 0
		for i := 0; i < span && outIdx < reqFrames; i++ {
			acc += dropped
			if acc >= span {
				acc -= span
				srcPos++
				continue
			}
			slot := int(srcPos % uint64(capF)) * Channels
			dst[outIdx*Channels] = b.buf[slot]
			dst[outIdx*Channels+1] = b.buf[slot+1]
			outIdx++
			srcPos++
		}
		// Fill any rounding remainder if outIdx < reqFrames.
		for outIdx < reqFrames && srcPos < w {
			slot := int(srcPos % uint64(capF)) * Channels
			dst[outIdx*Channels] = b.buf[slot]
			dst[outIdx*Channels+1] = b.buf[slot+1]
			outIdx++
			srcPos++
		}
		b.readIdx.Store(srcPos)
		b.driftDropped.Add(uint64(dropped))
		return outIdx
	}

	toRead := reqFrames
	if toRead > avail {
		toRead = avail
	}

	if toRead > 0 {
		capF := b.cfg.CapacityFrames
		start := int(r % uint64(capF))
		first := capF - start
		if first > toRead {
			first = toRead
		}
		copy(dst[:first*Channels], b.buf[start*Channels:(start+first)*Channels])
		if rem := toRead - first; rem > 0 {
			copy(dst[first*Channels:toRead*Channels], b.buf[0:rem*Channels])
		}
		b.readIdx.Store(r + uint64(toRead))
	}

	if toRead < reqFrames {
		silenceStart := toRead * Channels
		for i := silenceStart; i < reqFrames*Channels; i++ {
			dst[i] = 0
		}
		b.underrunSilence.Add(uint64(reqFrames - toRead))
	}

	return toRead
}
