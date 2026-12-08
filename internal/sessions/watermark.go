package sessions

import (
	"bytes"
	"image"
	"image/color"
	"image/draw"
	"image/png"
	"sync"
	"time"

	"golang.org/x/image/font"
	"golang.org/x/image/font/gofont/gobold"
	"golang.org/x/image/font/opentype"
	"golang.org/x/image/math/fixed"
)

var (
	wmFaceOnce sync.Once
	wmFace     font.Face
	wmFaceErr  error
)

func watermarkFace() (font.Face, error) {
	wmFaceOnce.Do(func() {
		f, err := opentype.Parse(gobold.TTF)
		if err != nil {
			wmFaceErr = err
			return
		}
		wmFace, wmFaceErr = opentype.NewFace(f, &opentype.FaceOptions{Size: 20, DPI: 72, Hinting: font.HintingFull})
	})
	return wmFace, wmFaceErr
}

// WatermarkPNG renders the per-session watermark: the user, the client
// address and the launch time, as translucent text with a dark outline so it
// shows on light and dark screens. Selkies composites it into every frame.
func WatermarkPNG(username, ip string, at time.Time) ([]byte, error) {
	face, err := watermarkFace()
	if err != nil {
		return nil, err
	}
	lines := []string{username}
	if ip != "" {
		lines = append(lines, ip)
	}
	lines = append(lines, at.UTC().Format("2006-01-02 15:04 UTC"))

	const pad, lineGap = 8, 6
	m := face.Metrics()
	lineH := (m.Ascent + m.Descent).Ceil()
	w := 0
	for _, l := range lines {
		if x := font.MeasureString(face, l).Ceil(); x > w {
			w = x
		}
	}
	width, height := w+2*pad, len(lines)*lineH+(len(lines)-1)*lineGap+2*pad
	img := image.NewNRGBA(image.Rect(0, 0, width, height))
	draw.Draw(img, img.Bounds(), image.Transparent, image.Point{}, draw.Src)

	text := func(c color.Color, dx, dy int) {
		d := &font.Drawer{Dst: img, Src: image.NewUniform(c), Face: face}
		for i, l := range lines {
			y := pad + i*(lineH+lineGap) + m.Ascent.Ceil()
			d.Dot = fixed.P(pad+dx, y+dy)
			d.DrawString(l)
		}
	}
	shadow := color.NRGBA{0, 0, 0, 110}
	for _, o := range [][2]int{{-1, 0}, {1, 0}, {0, -1}, {0, 1}, {1, 1}} {
		text(shadow, o[0], o[1])
	}
	text(color.NRGBA{255, 255, 255, 120}, 0, 0)

	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}
