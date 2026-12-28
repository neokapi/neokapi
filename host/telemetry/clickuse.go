package telemetry

import (
	"slices"
	"sync"
)

// Click is a click of a person on a screen of Kapi Desktop: its position in the
// window and the size of the window, in pixels.
type Click struct {
	Screen string `json:"screen"`
	X      int    `json:"x"`
	Y      int    `json:"y"`
	Width  int    `json:"width"`
	Height int    `json:"height"`
}

// HeatmapScreens names the screens whose clicks are collected: Home, a project's
// Home and a document. The frontend has the same names
// (apps/kapi-desktop/frontend/src/lib/heatmap.ts).
var HeatmapScreens = []string{"document", "home", "project"}

// heatmapAddress is where the address of each screen begins. PostHog stores a
// click under an address. No host can have a name that ends with .invalid.
const heatmapAddress = "https://kapi-desktop.invalid/"

const (
	// clickGrid is the step, in pixels, of each position and size that is sent.
	// PostHog stores a click on the same grid.
	clickGrid = 16
	// maxWindow is the largest side of a window. A larger one is an error.
	maxWindow = 20000
	// maxClicks is how many clicks wait in memory. Further ones are dropped.
	maxClicks = 1000
	// maxClicksInEvent is how many clicks one event has.
	maxClicksInEvent = 100
)

// clickPoint is one click as PostHog reads it. TargetFixed is true for each
// click: Y is a position in the window, also when the page is scrolled.
type clickPoint struct {
	X           int    `json:"x"`
	Y           int    `json:"y"`
	TargetFixed bool   `json:"target_fixed"`
	Type        string `json:"type"`
}

// screenClicks are clicks on one screen, in windows of one size.
type screenClicks struct {
	screen        string
	width, height int
	points        []clickPoint
}

// cleanClicks returns the value of $heatmap_data for screenClicks: the clicks by
// the address of their screen. It returns nil for a value of another type.
func cleanClicks(value any) any {
	c, ok := value.(screenClicks)
	if !ok || !slices.Contains(HeatmapScreens, c.screen) {
		return nil
	}
	return map[string][]clickPoint{heatmapAddress + c.screen: c.points}
}

// ClickUse collects the clicks on HeatmapScreens until Capture. The zero value
// is ready to use. It keeps them in memory and writes nothing.
type ClickUse struct {
	mu     sync.Mutex
	clicks []screenClicks
	count  int
}

// Add keeps a click. It drops one on another screen or outside the window.
func (u *ClickUse) Add(c Click) {
	inWindow := c.X >= 0 && c.X < c.Width && c.Width <= maxWindow &&
		c.Y >= 0 && c.Y < c.Height && c.Height <= maxWindow
	if !inWindow || !slices.Contains(HeatmapScreens, c.Screen) {
		return
	}
	width, height := onGrid(c.Width), onGrid(c.Height)
	point := clickPoint{X: onGrid(c.X), Y: onGrid(c.Y), TargetFixed: true, Type: "click"}

	u.mu.Lock()
	defer u.mu.Unlock()
	if u.count >= maxClicks {
		return
	}
	u.count++
	i := slices.IndexFunc(u.clicks, func(s screenClicks) bool {
		return s.screen == c.Screen && s.width == width && s.height == height
	})
	if i < 0 {
		i = len(u.clicks)
		u.clicks = append(u.clicks, screenClicks{screen: c.Screen, width: width, height: height})
	}
	u.clicks[i].points = append(u.clicks[i].points, point)
}

// onGrid returns the multiple of clickGrid that is nearest to v.
func onGrid(v int) int { return (v + clickGrid/2) / clickGrid * clickGrid }

// Capture records the clicks since the last call with client, in events that
// each have one screen and one size of the window. A nil client drops them.
func (u *ClickUse) Capture(client *Client) {
	u.mu.Lock()
	clicks := u.clicks
	u.clicks, u.count = nil, 0
	u.mu.Unlock()
	for _, c := range clicks {
		for points := range slices.Chunk(c.points, maxClicksInEvent) {
			client.Capture(EventHeatmap, map[string]any{
				"$heatmap_data":    screenClicks{screen: c.screen, points: points},
				"$viewport_width":  c.width,
				"$viewport_height": c.height,
			})
		}
	}
}
