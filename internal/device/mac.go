package device

import (
	"fmt"
	"image"

	"rd2bot/internal/mac"
)

// Mac pilote une fenêtre macOS via CoreGraphics.
type Mac struct {
	owner, title string
	win          mac.Window
	capW, capH   int
	scale        float64 // pixels de capture par point écran (2.0 sur Retina)
}

// NewMac trouve la fenêtre et calcule son échelle de capture.
func NewMac(owner, title string) (*Mac, error) {
	d := &Mac{owner: owner, title: title}
	if err := d.Refresh(); err != nil {
		return nil, err
	}
	return d, nil
}

func (d *Mac) Name() string {
	return fmt.Sprintf("%q %dx%d @%.0f,%.0f",
		d.win.Title, int(d.win.W), int(d.win.H), d.win.X, d.win.Y)
}

func (d *Mac) Refresh() error {
	w, err := mac.FindWindow(d.owner, "")
	if err != nil {
		return err
	}
	if d.title != "" {
		if w2, err2 := mac.FindWindow(d.owner, d.title); err2 == nil {
			w = w2
		}
	}
	d.win = w

	// Une capture est nécessaire pour connaître l'échelle réelle (Retina 2x ou
	// écran non-Retina 1x), et donc la taille des images que produira Capture.
	img, err := mac.CaptureWindow(w.ID)
	if err != nil {
		return err
	}
	d.capW, d.capH = img.Bounds().Dx(), img.Bounds().Dy()
	scale := float64(d.capW) / w.W
	if scale <= 0 {
		scale = 1
	}
	d.scale = scale
	return nil
}

func (d *Mac) CaptureSize() (int, int) { return d.capW, d.capH }

func (d *Mac) ToInput(px, py int) (float64, float64) {
	return d.win.X + float64(px)/d.scale, d.win.Y + float64(py)/d.scale
}

func (d *Mac) ToCapture(x, y float64) (int, int) {
	return int((x - d.win.X) * d.scale), int((y - d.win.Y) * d.scale)
}

func (d *Mac) Bounds() (float64, float64, float64, float64) {
	return d.win.X, d.win.Y, d.win.W, d.win.H
}

func (d *Mac) Capture() (*image.RGBA, error) {
	img, err := mac.CaptureWindow(d.win.ID)
	if err != nil {
		return nil, err
	}
	d.capW, d.capH = img.Bounds().Dx(), img.Bounds().Dy()
	return img, nil
}

func (d *Mac) Tap(x, y float64) { mac.Tap(x, y) }

func (d *Mac) Drag(x1, y1, x2, y2 float64, steps int) {
	mac.Drag(x1, y1, x2, y2, steps)
}

func (d *Mac) Press(x, y float64) { mac.MouseDown(x, y) }

func (d *Mac) DragHeld(x1, y1, x2, y2 float64, steps, stepMS, dropMS int) {
	mac.DragHeld(x1, y1, x2, y2, steps, stepMS, dropMS)
}

func (d *Mac) WiggleRelease(x, y float64, dist int) {
	mac.WiggleRelease(x, y, dist)
}
