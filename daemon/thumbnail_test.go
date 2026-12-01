package main

import (
	"bytes"
	"image"
	"image/png"
	"os"
	"path/filepath"
	"testing"
)

func TestThumbnailFrom(t *testing.T) {
	dir := t.TempDir()
	write := func(name string, data []byte) string {
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, data, 0o600); err != nil {
			t.Fatal(err)
		}
		return path
	}
	frame := func(side int) []byte {
		var b bytes.Buffer
		if err := png.Encode(&b, image.NewRGBA(image.Rect(0, 0, side, side))); err != nil {
			t.Fatal(err)
		}
		return b.Bytes()
	}

	got := thumbnailFrom(write("frame.png", frame(64)))
	if !bytes.HasPrefix(got, []byte{0xff, 0xd8, 0xff}) {
		t.Fatalf("a PNG frame came out as %x, want a JPEG", got[:min(len(got), 4)])
	}
	for name, path := range map[string]string{
		"no path":      "",
		"missing":      filepath.Join(dir, "missing.png"),
		"not an image": write("a.png", []byte("not an image")),
		"too large":    write("big.png", frame(maxFrameSide+1)),
	} {
		if thumbnailFrom(path) != nil {
			t.Errorf("%s gave a thumbnail", name)
		}
	}
}
