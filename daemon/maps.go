package main

import (
	"context"
	"errors"
	"fmt"
	"image"
	"image/draw"
	"image/png"
	"io"
	"math"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"time"

	"github.com/MawCeron/Wassup/daemon/ipc"
)

const (
	// The map of a place, in pixels, and how close it looks: 16 shows the
	// names of the streets around.
	mapWidth, mapHeight, mapZoom = 300, 150, 16
	// OpenStreetMap serves its map in squares of this size.
	tileSize     = 256
	tileMaxBytes = 1 << 20
	// The map ends here, as the projection stretches the poles forever.
	mapMaxLatitude = 85.0511
)

// tileServer serves the squares. Its usage policy asks to say which
// application it is and to keep what was fetched.
var (
	tileServer = "https://tile.openstreetmap.org"
	tileClient = &http.Client{Timeout: 30 * time.Second}
)

const tileUserAgent = "Wassup (WhatsApp client for Linux)"

func exists(path string) bool {
	_, err := os.Stat(path)
	return path != "" && err == nil
}

// mapPath is where the map around a point is cached. Points a metre apart
// share one.
func (a *account) mapPath(latitude, longitude float64) string {
	if a.mediaDir == "" {
		return ""
	}
	return filepath.Join(a.mediaDir, fmt.Sprintf("map-%.5f,%.5f.png", latitude, longitude))
}

// fetchMap gets the map around a point in the background, unless it is
// cached, and tells every UI.
func (d *daemon) fetchMap(a *account, latitude, longitude float64) {
	path := a.mapPath(latitude, longitude)
	if path == "" || !a.maps.Load() || !validPoint(latitude, longitude) {
		return
	}
	a.inBackground("map/"+path, func() {
		if !exists(path) {
			ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
			defer cancel()
			if err := saveMap(ctx, latitude, longitude, path); err != nil {
				a.log.Warn("fetch map", "err", err) // Not where.
				return
			}
			if err := evictMedia(filepath.Dir(a.mediaDir), a.cacheLimit()); err != nil {
				a.log.Warn("media cache cleanup", "err", err)
			}
		}
		d.broadcast(&ipc.Event{Kind: &ipc.Event_MapReady{MapReady: &ipc.MapReady{
			AccountId: a.id, Latitude: latitude, Longitude: longitude, Path: path}}})
	})
}

func saveMap(ctx context.Context, latitude, longitude float64, path string) error {
	picture, err := drawMap(ctx, latitude, longitude)
	if err != nil {
		return err
	}
	// Written aside and renamed, so half a map is never shown.
	tmp, err := os.CreateTemp(filepath.Dir(path), ".map-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	err = png.Encode(tmp, picture)
	if closeErr := tmp.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return err
	}
	return os.Rename(tmp.Name(), path)
}

// mapCorner is the top left pixel of the map centered on a point, counted
// from the top left of the whole world's map.
func mapCorner(latitude, longitude float64) image.Point {
	world := float64(tileSize << mapZoom)
	rad := max(-mapMaxLatitude, min(mapMaxLatitude, latitude)) * math.Pi / 180
	x := (longitude + 180) / 360 * world
	y := (1 - math.Asinh(math.Tan(rad))/math.Pi) / 2 * world
	return image.Pt(int(math.Floor(x))-mapWidth/2, int(math.Floor(y))-mapHeight/2)
}

// drawMap joins the squares that cover the map around a point.
func drawMap(ctx context.Context, latitude, longitude float64) (image.Image, error) {
	corner := mapCorner(latitude, longitude)
	area := image.Rectangle{Min: corner, Max: corner.Add(image.Pt(mapWidth, mapHeight))}
	picture := image.NewRGBA(area)
	const count = 1 << mapZoom
	for row := area.Min.Y >> 8; row<<8 < area.Max.Y; row++ {
		if row < 0 || row >= count {
			continue // Beyond the poles.
		}
		for column := area.Min.X >> 8; column<<8 < area.Max.X; column++ {
			// East of the last column comes the first one.
			tile, err := fetchTile(ctx, (column+count)%count, row)
			if err != nil {
				return nil, err
			}
			at := image.Pt(column*tileSize, row*tileSize)
			draw.Draw(picture, image.Rectangle{Min: at, Max: at.Add(image.Pt(tileSize, tileSize))}, tile, tile.Bounds().Min, draw.Src)
		}
	}
	return picture, nil
}

func fetchTile(ctx context.Context, column, row int) (image.Image, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, fmt.Sprintf("%s/%d/%d/%d.png", tileServer, mapZoom, column, row), nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", tileUserAgent)
	resp, err := tileClient.Do(req)
	if err != nil {
		// Without the address, which says where the place is.
		return nil, fmt.Errorf("map server: %w", unwrapURL(err))
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("map server: %s", resp.Status)
	}
	tile, err := png.Decode(io.LimitReader(resp.Body, tileMaxBytes))
	if err != nil {
		return nil, fmt.Errorf("map server: %w", err)
	}
	if tile.Bounds().Dx() != tileSize || tile.Bounds().Dy() != tileSize {
		return nil, fmt.Errorf("map server: a square of %v", tile.Bounds().Size())
	}
	return tile, nil
}

// unwrapURL takes the address out of an HTTP client's error.
func unwrapURL(err error) error {
	var u *url.Error
	if errors.As(err, &u) {
		return u.Err
	}
	return err
}
