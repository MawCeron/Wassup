package main

import (
	"bytes"
	"image"
	"image/jpeg"
	"os"
)

const (
	// maxFrameBytes and maxFrameSide bound the frame the UI hands over, which
	// is a small preview; anything larger is not one.
	maxFrameBytes = 4 << 20
	maxFrameSide  = 1024
	// thumbnailQuality is the JPEG quality of a thumbnail.
	thumbnailQuality = 75
)

// thumbnailFrom reads the image the UI made from a frame of a video and
// returns it as the JPEG WhatsApp carries as a video's thumbnail, or nil when
// there is none or it is not a usable image.
func thumbnailFrom(path string) []byte {
	if path == "" {
		return nil
	}
	info, err := os.Stat(path)
	if err != nil || !info.Mode().IsRegular() || info.Size() == 0 || info.Size() > maxFrameBytes {
		return nil
	}
	f, err := os.Open(path)
	if err != nil {
		return nil
	}
	defer f.Close()
	frame, _, err := image.Decode(f)
	if err != nil {
		return nil
	}
	if b := frame.Bounds(); b.Dx() > maxFrameSide || b.Dy() > maxFrameSide {
		return nil
	}
	var out bytes.Buffer
	if jpeg.Encode(&out, frame, &jpeg.Options{Quality: thumbnailQuality}) != nil {
		return nil
	}
	return out.Bytes()
}
