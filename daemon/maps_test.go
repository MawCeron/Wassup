package main

import (
	"context"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"

	"go.mau.fi/whatsmeow/proto/waE2E"
	"google.golang.org/protobuf/proto"
)

// serveTiles stands for the map server: every square is of one color, which
// says its column and row. It returns the paths asked for.
func serveTiles(t *testing.T) func() []string {
	t.Helper()
	var mu sync.Mutex
	var asked []string
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		asked = append(asked, r.URL.Path)
		mu.Unlock()
		if !strings.HasPrefix(r.UserAgent(), "Wassup") {
			t.Errorf("user agent %q", r.UserAgent())
		}
		var z, x, y int
		if _, err := fmt.Sscanf(r.URL.Path, "/%d/%d/%d.png", &z, &x, &y); err != nil || z != mapZoom || x < 0 || y < 0 || x >= 1<<z || y >= 1<<z {
			t.Errorf("asked for %s", r.URL.Path)
		}
		tile := image.NewRGBA(image.Rect(0, 0, tileSize, tileSize))
		for i := range tile.Pix {
			tile.Pix[i] = []uint8{uint8(x), uint8(y), 0, 255}[i%4]
		}
		png.Encode(w, tile)
	}))
	old := tileServer
	tileServer = s.URL
	t.Cleanup(func() { tileServer = old; s.Close() })
	return func() []string { mu.Lock(); defer mu.Unlock(); return asked }
}

func TestMapIsCenteredOnThePoint(t *testing.T) {
	asked := serveTiles(t)
	// The square of this place is 14721, 29160: from the formula OpenStreetMap publishes.
	m, err := drawMap(context.Background(), 19.4326, -99.1332)
	if err != nil {
		t.Fatal(err)
	}
	if m.Bounds().Dx() != mapWidth || m.Bounds().Dy() != mapHeight {
		t.Fatalf("size %v", m.Bounds())
	}
	center := m.Bounds().Min.Add(image.Pt(mapWidth/2, mapHeight/2))
	if got := m.At(center.X, center.Y); got != (color.RGBA{uint8(14721 & 255), uint8(29160 & 255), 0, 255}) {
		t.Fatalf("center %v, asked for %v", got, asked())
	}
	if n := len(asked()); n < 2 || n > 6 {
		t.Fatalf("%d squares", n)
	}
}

func TestMapAtTheEdgesOfTheWorld(t *testing.T) {
	serveTiles(t) // Fails when asked for a square that does not exist.
	for _, p := range [][2]float64{{0, 180}, {0, -180}, {90, 0}, {-90, 0}, {90, 180}} {
		if _, err := drawMap(context.Background(), p[0], p[1]); err != nil {
			t.Fatalf("%v: %v", p, err)
		}
	}
}

func TestMapIsCachedShownAndDeleted(t *testing.T) {
	serveTiles(t)
	a := testAccount(t)
	a.mediaDir = t.TempDir()
	path := a.mapPath(19.4326, -99.1332)
	if err := saveMap(context.Background(), 19.4326, -99.1332, path); err != nil {
		t.Fatal(err)
	}
	place := &waE2E.Message{LocationMessage: &waE2E.LocationMessage{DegreesLatitude: proto.Float64(19.4326), DegreesLongitude: proto.Float64(-99.1332)}}
	if m := saveShared(t, a, "off", place); m.Place.MapPath != "" {
		t.Fatalf("shown with maps off: %v", m.Place)
	}
	a.maps.Store(true)
	m := saveShared(t, a, "on", place)
	if m.Place.MapPath != path {
		t.Fatalf("%v", m.Place)
	}
	found := false
	for _, f := range a.filesOnlyOf(context.Background(), m.ChatJid, m.Id) {
		found = found || f == path
	}
	if !found {
		t.Fatal("deleting the message leaves its map")
	}
}

func TestMapErrorsDoNotSayWhere(t *testing.T) {
	s := httptest.NewServer(http.NotFoundHandler())
	old := tileServer
	tileServer = s.URL
	defer func() { tileServer = old }()
	dir := t.TempDir()
	check := func() {
		t.Helper()
		err := saveMap(context.Background(), 19.4326, -99.1332, dir+"/map.png")
		if err == nil || strings.Contains(err.Error(), "14721") {
			t.Fatalf("%v", err)
		}
	}
	check()
	s.Close()
	check()
	if files, _ := os.ReadDir(dir); len(files) != 0 {
		t.Fatalf("left %v", files)
	}
}
