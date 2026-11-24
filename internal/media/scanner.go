package media

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/dhowden/tag"
	"github.com/hajimehoshi/go-mp3"
	"github.com/mikkyang/id3-go"
	"github.com/s2gamb/music/internal/models"
)

func sanitize(s string) string {
	return strings.ReplaceAll(s, "\x00", "")
}

// GetTrackInfo extracts metadata and duration from an MP3 or FLAC file.
func GetTrackInfo(filePath, fileName string) (models.Track, error) {
	ext := strings.ToLower(filepath.Ext(filePath))
	if ext == ".flac" {
		return getFlacTrackInfo(filePath, fileName)
	}
	return getMp3TrackInfo(filePath, fileName)
}

func getMp3TrackInfo(filePath, fileName string) (models.Track, error) {
	track := models.Track{
		Filename: fileName,
	}

	// 1. Read ID3 tags
	mp3File, err := id3.Open(filePath)
	if err == nil {
		defer mp3File.Close()
		track.Title = sanitize(strings.TrimSpace(mp3File.Title()))
		track.Artist = sanitize(strings.TrimSpace(mp3File.Artist()))
		track.Album = sanitize(strings.TrimSpace(mp3File.Album()))
	}

	// 2. Calculate duration
	file, err := os.Open(filePath)
	if err != nil {
		return track, err
	}
	defer file.Close()

	decoder, err := mp3.NewDecoder(file)
	if err != nil {
		return track, err
	}

	samples := decoder.Length() / 4
	track.Duration = time.Duration(samples) * time.Second / time.Duration(decoder.SampleRate())

	return track, nil
}

func getFlacTrackInfo(filePath, fileName string) (models.Track, error) {
	track := models.Track{
		Filename: fileName,
	}

	// 1. Read tags using dhowden/tag
	file, err := os.Open(filePath)
	if err != nil {
		return track, err
	}
	defer file.Close()

	m, err := tag.ReadFrom(file)
	if err == nil {
		track.Title = sanitize(strings.TrimSpace(m.Title()))
		track.Artist = sanitize(strings.TrimSpace(m.Artist()))
		track.Album = sanitize(strings.TrimSpace(m.Album()))
	}

	// 2. Seek back to parse STREAMINFO
	_, err = file.Seek(0, 0)
	if err != nil {
		return track, err
	}

	// Read STREAMINFO block (starts at offset 4, length is 4 bytes header + 34 bytes block data = 38 bytes)
	// We read first 42 bytes to check "fLaC" signature (4 bytes) and STREAMINFO block (4 bytes header + 34 bytes data)
	data := make([]byte, 42)
	n, err := file.Read(data)
	if err != nil {
		return track, err
	}
	if n < 42 {
		return track, fmt.Errorf("file too short to be a valid FLAC")
	}

	if string(data[:4]) != "fLaC" {
		return track, fmt.Errorf("not a valid FLAC file (missing signature)")
	}

	// First metadata block header: data[4:8]
	// bit 0 (last block flag), bits 1-7 (block type, 0 = STREAMINFO)
	blockType := data[4] & 0x7F
	if blockType != 0 {
		return track, fmt.Errorf("first metadata block is not STREAMINFO (type %d)", blockType)
	}

	// Block length (bits 8-31 of header, 3 bytes)
	blockLength := int(data[5])<<16 | int(data[6])<<8 | int(data[7])
	if blockLength < 34 {
		return track, fmt.Errorf("STREAMINFO block length too short: %d", blockLength)
	}

	// STREAMINFO data is data[8:42]
	streamInfo := data[8:42]

	// sample rate: 20 bits at bits 80-99 (bytes 10, 11, and high 4 bits of 12)
	sampleRate := (uint32(streamInfo[10]) << 12) | (uint32(streamInfo[11]) << 4) | (uint32(streamInfo[12]) >> 4)

	// total samples: 36 bits at bits 108-143 (low 4 bits of byte 13, and bytes 14, 15, 16, 17)
	totalSamples := (uint64(streamInfo[13]&0x0F) << 32) | (uint64(streamInfo[14]) << 24) | (uint64(streamInfo[15]) << 16) | (uint64(streamInfo[16]) << 8) | uint64(streamInfo[17])

	if sampleRate > 0 {
		track.Duration = time.Duration(totalSamples) * time.Second / time.Duration(sampleRate)
	}

	return track, nil
}

