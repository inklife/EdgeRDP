package main

import (
	"bytes"
	"image"
	"image/color"
	"image/draw"
	"image/png"
	"net/http"
	"strings"
)

var digitGlyphs = map[rune][7]string{
	'0': {"111", "101", "101", "101", "101", "101", "111"},
	'1': {"010", "110", "010", "010", "010", "010", "111"},
	'2': {"111", "001", "001", "111", "100", "100", "111"},
	'3': {"111", "001", "001", "111", "001", "001", "111"},
	'4': {"101", "101", "101", "111", "001", "001", "001"},
	'5': {"111", "100", "100", "111", "001", "001", "111"},
	'6': {"111", "100", "100", "111", "101", "101", "111"},
	'7': {"111", "001", "001", "010", "010", "010", "010"},
	'8': {"111", "101", "101", "111", "101", "101", "111"},
	'9': {"111", "101", "101", "111", "001", "001", "111"},
	'+': {"000", "010", "010", "111", "010", "010", "000"},
}

func renderCaptchaPNG(text string) ([]byte, error) {
	const width = 180
	const height = 56
	img := image.NewRGBA(image.Rect(0, 0, width, height))
	draw.Draw(img, img.Bounds(), &image.Uniform{C: color.RGBA{248, 251, 255, 255}}, image.Point{}, draw.Src)

	for i := 0; i < 120; i++ {
		x := randomInt(width)
		y := randomInt(height)
		img.Set(x, y, color.RGBA{uint8(120 + randomInt(90)), uint8(120 + randomInt(90)), uint8(120 + randomInt(90)), 255})
	}
	for i := 0; i < 5; i++ {
		x1, y1 := randomInt(width), randomInt(height)
		x2, y2 := randomInt(width), randomInt(height)
		drawLine(img, x1, y1, x2, y2, color.RGBA{uint8(90 + randomInt(100)), uint8(120 + randomInt(90)), uint8(150 + randomInt(80)), 180})
	}

	x := 18 + randomInt(8)
	for _, r := range strings.ReplaceAll(text, " ", "") {
		drawGlyph(img, r, x, 13+randomInt(6), 4, color.RGBA{35, 61, 95, 255})
		x += 25
		if r == '+' {
			x += 3
		}
	}

	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

func drawGlyph(img *image.RGBA, r rune, x, y, scale int, c color.Color) {
	glyph, ok := digitGlyphs[r]
	if !ok {
		return
	}
	for row, line := range glyph {
		for col, bit := range line {
			if bit != '1' {
				continue
			}
			rect := image.Rect(x+col*scale, y+row*scale, x+(col+1)*scale-1, y+(row+1)*scale-1)
			draw.Draw(img, rect, &image.Uniform{C: c}, image.Point{}, draw.Src)
		}
	}
}

func drawLine(img *image.RGBA, x0, y0, x1, y1 int, c color.Color) {
	dx := absInt(x1 - x0)
	dy := -absInt(y1 - y0)
	sx := -1
	if x0 < x1 {
		sx = 1
	}
	sy := -1
	if y0 < y1 {
		sy = 1
	}
	err := dx + dy
	for {
		if image.Pt(x0, y0).In(img.Bounds()) {
			img.Set(x0, y0, c)
		}
		if x0 == x1 && y0 == y1 {
			return
		}
		e2 := 2 * err
		if e2 >= dy {
			err += dy
			x0 += sx
		}
		if e2 <= dx {
			err += dx
			y0 += sy
		}
	}
}

func absInt(v int) int {
	if v < 0 {
		return -v
	}
	return v
}

func (a *API) handleCaptchaImage(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	id := strings.TrimSpace(r.URL.Query().Get("id"))
	question, ok := a.limiter.getCaptchaQuestion(id)
	if !ok {
		writeError(w, http.StatusNotFound, "captcha not found")
		return
	}
	data, err := renderCaptchaPNG(question)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "captcha render failed")
		return
	}
	w.Header().Set("Content-Type", "image/png")
	w.Header().Set("Cache-Control", "no-store")
	_, _ = w.Write(data)
}
