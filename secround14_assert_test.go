package ops

import (
	"encoding/binary"
	"testing"
)

// A guard whose removal only makes the code behind it crash is held by luck: the
// suite goes red from the panic, and no assertion says what the guard is for.
// These two turn the panic into the assertion.

func TestSecR14NilPictureWeighsNothingWithoutPanicking(t *testing.T) {
	defer func() {
		if r := recover(); r != nil {
			t.Errorf("pictureSize(nil) panicked: %v", r)
		}
	}()
	if got := pictureSize(nil); got != 0 {
		t.Errorf("pictureSize(nil) = %d, want 0", got)
	}
}

func TestSecR14PNGChunkLongerThanTheFileIsRefusedWithoutPanicking(t *testing.T) {
	data := []byte("\x89PNG\r\n\x1a\n")
	hdr := make([]byte, 8)
	binary.BigEndian.PutUint32(hdr, 1000)
	copy(hdr[4:], "pHYs")
	data = append(data, hdr...)
	data = append(data, make([]byte, 20)...)
	defer func() {
		if r := recover(); r != nil {
			t.Errorf("pngDPI on a chunk longer than the file panicked: %v", r)
		}
	}()
	if _, _, ok := pngDPI(data); ok {
		t.Error("a chunk longer than the file must be refused")
	}
	if !chunkOverruns(1000, 20) || chunkOverruns(20, 20) {
		t.Error("chunkOverruns must be true past the end and false at it")
	}
}
