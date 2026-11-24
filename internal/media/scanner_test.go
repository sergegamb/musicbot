package media

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestGetFlacTrackInfo(t *testing.T) {
	// Create a temporary mock FLAC file
	tempDir, err := os.MkdirTemp("", "flac_test")
	if err != nil {
		t.Fatalf("failed to create temp dir: %v", err)
	}
	defer os.RemoveAll(tempDir)

	mockFlacPath := filepath.Join(tempDir, "test.flac")

	// Construct header and STREAMINFO block
	// 4 bytes: "fLaC"
	// 4 bytes: metadata block header (last block flag = 0, block type = 0, length = 34)
	// 34 bytes: STREAMINFO block
	data := make([]byte, 42)
	copy(data[0:4], "fLaC")
	data[4] = 0x00
	data[5] = 0x00
	data[6] = 0x00
	data[7] = 0x22 // 34 bytes length

	// STREAMINFO fields:
	// min/max block size (4 bytes), min/max frame size (6 bytes) -> bytes 8-17 (offset 8 to 17)
	// sample rate: 20 bits at STREAMINFO bytes 10, 11, and high 4 bits of 12 (offsets 18, 19, 20)
	// We want sample rate = 44100 (0x0AC44)
	data[18] = 0x0A
	data[19] = 0xC4
	// channels/bits-per-sample: 3 bits channels, 5 bits bits-per-sample
	// byte 12 (offset 20): high 4 bits of sample rate (0x4), 3 bits channels (2 = 010), 1 bit bps (0) -> 0100 0100 = 0x44
	data[20] = 0x44
	// byte 13 (offset 21): remaining 4 bits bps (1111 = 0xF), high 4 bits total samples (0x0) -> 0xF0
	data[21] = 0xF0
	// total samples: 36 bits at STREAMINFO bytes 13 (low 4 bits), 14, 15, 16, 17 (offsets 21-25)
	// We want total samples = 220500 (0x035D54)
	data[22] = 0x00
	data[23] = 0x03
	data[24] = 0x5D
	data[25] = 0x54

	err = os.WriteFile(mockFlacPath, data, 0644)
	if err != nil {
		t.Fatalf("failed to write mock flac file: %v", err)
	}

	track, err := GetTrackInfo(mockFlacPath, "test.flac")
	if err != nil {
		t.Fatalf("GetTrackInfo failed: %v", err)
	}

	if track.Filename != "test.flac" {
		t.Errorf("expected filename 'test.flac', got %q", track.Filename)
	}

	expectedDuration := 5 * time.Second
	if track.Duration != expectedDuration {
		t.Errorf("expected duration %v, got %v", expectedDuration, track.Duration)
	}
}
