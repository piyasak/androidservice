package mock

import (
	"bytes"
	"image"
	"image/color"
	"image/draw"
	"image/jpeg"

	"github.com/piyasak/androidservice/adapters"
	"golang.org/x/image/font"
	"golang.org/x/image/font/basicfont"
	"golang.org/x/image/math/fixed"
)

// render draws the logical UI tree into a JPEG. A "MOCK DEVICE" banner is always drawn.
func render(tree adapters.UINode, dark bool) ([]byte, error) {
	img := image.NewRGBA(image.Rect(0, 0, logicalW, logicalH))
	bg, fg, btn := color.RGBA{245, 246, 250, 255}, color.RGBA{20, 24, 33, 255}, color.RGBA{37, 99, 235, 255}
	if dark {
		bg, fg = color.RGBA{17, 24, 39, 255}, color.RGBA{229, 231, 235, 255}
	}
	draw.Draw(img, img.Bounds(), &image.Uniform{bg}, image.Point{}, draw.Src)
	draw.Draw(img, image.Rect(0, 0, logicalW, 18), &image.Uniform{color.RGBA{180, 83, 9, 255}}, image.Point{}, draw.Src)
	text(img, 6, 13, "MOCK DEVICE - simulated, not Android", color.RGBA{255, 255, 255, 255})
	for _, nd := range tree.Children {
		r := image.Rect(nd.Bounds[0], nd.Bounds[1], nd.Bounds[2], nd.Bounds[3])
		tc := fg
		switch nd.Class {
		case "android.widget.Button", "android.widget.Switch":
			draw.Draw(img, r, &image.Uniform{btn}, image.Point{}, draw.Src)
			tc = color.RGBA{255, 255, 255, 255}
		case "android.widget.EditText":
			outline(img, r, color.RGBA{148, 163, 184, 255})
			if nd.Text == "" && nd.ContentDesc != "" {
				text(img, r.Min.X+8, r.Min.Y+(r.Dy()+9)/2, nd.ContentDesc, color.RGBA{148, 163, 184, 255})
				continue
			}
		}
		text(img, r.Min.X+8, r.Min.Y+(r.Dy()+9)/2, nd.Text, tc)
	}
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, img, &jpeg.Options{Quality: 70}); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

func text(img *image.RGBA, x, y int, s string, c color.Color) {
	d := &font.Drawer{Dst: img, Src: image.NewUniform(c), Face: basicfont.Face7x13, Dot: fixed.P(x, y)}
	if len(s) > 46 {
		s = s[:46]
	}
	d.DrawString(s)
}

func outline(img *image.RGBA, r image.Rectangle, c color.Color) {
	u := &image.Uniform{c}
	draw.Draw(img, image.Rect(r.Min.X, r.Min.Y, r.Max.X, r.Min.Y+1), u, image.Point{}, draw.Src)
	draw.Draw(img, image.Rect(r.Min.X, r.Max.Y-1, r.Max.X, r.Max.Y), u, image.Point{}, draw.Src)
	draw.Draw(img, image.Rect(r.Min.X, r.Min.Y, r.Min.X+1, r.Max.Y), u, image.Point{}, draw.Src)
	draw.Draw(img, image.Rect(r.Max.X-1, r.Min.Y, r.Max.X, r.Max.Y), u, image.Point{}, draw.Src)
}
