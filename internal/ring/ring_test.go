package ring

import (
	"sync"
	"testing"
)

func TestBuffer_Wraparound(t *testing.T) {
	b := New(Config{
		CapacityFrames:  8,
		TargetFrames:    4,
		HighWaterFrames: 6,
	})

	// Write 6, read 4 -> readIdx=4, writeIdx=6.
	in1 := make([]float32, 6*Channels)
	for i := range 6 {
		in1[i*2] = float32(i + 1)
		in1[i*2+1] = float32(-(i + 1))
	}
	if n := b.Write(in1); n != 6 {
		t.Fatalf("Write returned %d, want 6", n)
	}
	out1 := make([]float32, 4*Channels)
	if n := b.Read(out1); n != 4 {
		t.Fatalf("Read returned %d, want 4", n)
	}
	for i := range 4 {
		if out1[i*2] != float32(i+1) || out1[i*2+1] != float32(-(i+1)) {
			t.Fatalf("out1[%d]=(%v,%v), want (%v,%v)", i, out1[i*2], out1[i*2+1], i+1, -(i + 1))
		}
	}

	// Write 5 more -> wraps past CapacityFrames=8 (2 + 5 = 7 <= 8).
	in2 := make([]float32, 5*Channels)
	for i := range 5 {
		in2[i*2] = float32(100 + i)
		in2[i*2+1] = float32(200 + i)
	}
	if n := b.Write(in2); n != 5 {
		t.Fatalf("Write wraparound returned %d, want 5", n)
	}

	out2 := make([]float32, 7*Channels)
	if n := b.Read(out2); n != 7 {
		t.Fatalf("Read wraparound returned %d, want 7", n)
	}
	// First 2 frames should be 5, 6 from in1; next 5 should be 100..104 from in2.
	if out2[0] != 5 || out2[2] != 6 {
		t.Fatalf("expected leftover frames 5, 6, got %v, %v", out2[0], out2[2])
	}
	for i := range 5 {
		gotL := out2[(2+i)*2]
		gotR := out2[(2+i)*2+1]
		if gotL != float32(100+i) || gotR != float32(200+i) {
			t.Fatalf("wrapped frame %d = (%v,%v), want (%v,%v)", i, gotL, gotR, 100+i, 200+i)
		}
	}
}

func TestBuffer_UnderrunYieldsSilence(t *testing.T) {
	b := New(DefaultConfig(48000))
	in := []float32{0.5, -0.5, 0.25, -0.25} // 2 frames
	b.Write(in)

	dst := make([]float32, 6*Channels)
	for i := range dst {
		dst[i] = 99.0 // poison buffer to ensure silence overwrites it
	}
	n := b.Read(dst)
	if n != 2 {
		t.Fatalf("Read returned %d, want 2", n)
	}
	if dst[0] != 0.5 || dst[1] != -0.5 || dst[2] != 0.25 || dst[3] != -0.25 {
		t.Fatalf("unexpected audio prefix: %v", dst[:4])
	}
	for i := 4; i < len(dst); i++ {
		if dst[i] != 0 {
			t.Fatalf("expected silence at dst[%d], got %v", i, dst[i])
		}
	}
	if stats := b.Stats(); stats.UnderrunSilenceFrames != 4 {
		t.Fatalf("UnderrunSilenceFrames = %d, want 4", stats.UnderrunSilenceFrames)
	}
}

func TestBuffer_OverrunAndDriftKeepLatencyBounded(t *testing.T) {
	cfg := DefaultConfig(48000) // cap=9600 (200ms), target=1920 (40ms), high=2880 (60ms)
	b := New(cfg)

	// 1. Overrun without consumer keeps BufferedFrames <= CapacityFrames.
	big := make([]float32, 12000*Channels)
	written := b.Write(big)
	if written != cfg.CapacityFrames {
		t.Fatalf("expected capped write of %d, got %d", cfg.CapacityFrames, written)
	}
	if b.BufferedFrames() != cfg.CapacityFrames {
		t.Fatalf("BufferedFrames=%d, want %d", b.BufferedFrames(), cfg.CapacityFrames)
	}
	if b.Stats().OverrunDroppedFrames == 0 {
		t.Fatal("expected OverrunDroppedFrames > 0")
	}

	// Drain back to 0.
	drain := make([]float32, cfg.CapacityFrames*Channels)
	b.Read(drain)
	if b.BufferedFrames() != 0 {
		t.Fatalf("expected 0 buffered frames after drain, got %d", b.BufferedFrames())
	}

	// 2. Simulate producer running ~2% faster than consumer over 10 seconds (1000 ticks of 10ms).
	// Producer writes 490 frames/tick, consumer reads 480 frames/tick.
	prodBuf := make([]float32, 490*Channels)
	for i := range prodBuf {
		prodBuf[i] = 0.1
	}
	consBuf := make([]float32, 480*Channels)
	maxSeen := 0
	for range 1000 {
		b.Write(prodBuf)
		b.Read(consBuf)
		if cur := b.BufferedFrames(); cur > maxSeen {
			maxSeen = cur
		}
	}
	if maxSeen > cfg.HighWaterFrames+490 {
		t.Fatalf("latency grew unbounded: maxSeen=%d > highWater+packet=%d", maxSeen, cfg.HighWaterFrames+490)
	}
	if b.Stats().DriftDroppedFrames == 0 {
		t.Fatal("expected DriftDroppedFrames > 0 under faster producer clock")
	}
}

func TestBuffer_ConcurrentSPSC(t *testing.T) {
	b := New(DefaultConfig(48000))
	const totalWrites = 500
	const chunkFrames = 240

	var wg sync.WaitGroup
	wg.Add(2)

	go func() {
		defer wg.Done()
		pkt := make([]float32, chunkFrames*Channels)
		for i := range totalWrites {
			for f := range chunkFrames {
				pkt[f*2] = float32(i)
				pkt[f*2+1] = float32(f)
			}
			b.Write(pkt)
		}
	}()

	go func() {
		defer wg.Done()
		out := make([]float32, chunkFrames*Channels)
		for range totalWrites {
			b.Read(out)
		}
	}()

	wg.Wait()
}
