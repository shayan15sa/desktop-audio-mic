//go:build windows

package backend

import (
	"testing"
	"unsafe"
)

func TestWindowsStructLayouts(t *testing.T) {
	var ext waveFormatExtensible
	if got := unsafe.Offsetof(ext.FormatTag); got != 0 {
		t.Fatalf("FormatTag offset = %d, want 0", got)
	}
	if got := unsafe.Offsetof(ext.CbSize); got != 16 {
		t.Fatalf("CbSize offset = %d, want 16", got)
	}
	if got := unsafe.Offsetof(ext.ValidBitsPerSample); got != 18 {
		t.Fatalf("ValidBitsPerSample offset = %d, want 18", got)
	}
	if got := unsafe.Offsetof(ext.ChannelMask); got != 20 {
		t.Fatalf("ChannelMask offset = %d, want 20", got)
	}
	if got := unsafe.Offsetof(ext.SubFormat); got != 24 {
		t.Fatalf("SubFormat offset = %d, want 24", got)
	}
	if got := unsafe.Sizeof(ext); got != 40 {
		t.Fatalf("WAVEFORMATEXTENSIBLE size = %d, want 40", got)
	}

	var pv propVariant
	if got := unsafe.Offsetof(pv.val); got != 8 {
		t.Fatalf("PROPVARIANT.val offset = %d, want 8", got)
	}
	if got := unsafe.Sizeof(pv); got != 24 {
		t.Fatalf("PROPVARIANT size = %d, want 24", got)
	}
}
