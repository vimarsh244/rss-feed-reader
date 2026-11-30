package web

import (
	"bytes"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"math"
	"net/http"
	"strings"
	"sync"
)

// The app icon follows each user's accent colour: the browser tab, the
// installed app and the home-screen icon all match what they picked in
// Settings. Icons are drawn here rather than shipped as files, one per accent.

type rgb struct{ r, g, b float64 }

func parseHex(s string) rgb {
	var c rgb
	var r, g, b int
	fmt.Sscanf(strings.TrimPrefix(s, "#"), "%02x%02x%02x", &r, &g, &b)
	c.r, c.g, c.b = float64(r), float64(g), float64(b)
	return c
}

func (c rgb) mix(o rgb, t float64) rgb {
	return rgb{c.r + (o.r-c.r)*t, c.g + (o.g-c.g)*t, c.b + (o.b-c.b)*t}
}

func (c rgb) String() string {
	return fmt.Sprintf("#%02x%02x%02x", uint8(math.Round(c.r)), uint8(math.Round(c.g)), uint8(math.Round(c.b)))
}

// accents matches the data-accent palette in app.css.
var accents = map[string]string{
	"orange": "#e8590c", "indigo": "#5b5bd6", "teal": "#0d9488", "rose": "#e11d48",
	"violet": "#8b5cf6", "blue": "#2563eb", "green": "#16a34a",
}

func accentOf(name string) (string, rgb) {
	if _, ok := accents[name]; !ok {
		name = "orange"
	}
	return name, parseHex(accents[name])
}

// stops gives the icon's diagonal gradient: lighter top-left, deeper bottom-right.
func stops(name string) [3]rgb {
	if name == "orange" { // the original artwork
		return [3]rgb{parseHex("#ff8a3d"), parseHex("#e8590c"), parseHex("#b8420a")}
	}
	_, base := accentOf(name)
	return [3]rgb{base.mix(rgb{255, 255, 255}, .25), base, base.mix(rgb{}, .22)}
}

func iconSVG(name string) []byte {
	s := stops(name)
	return []byte(fmt.Sprintf(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 512 512">
  <defs>
    <linearGradient id="g" x1="0" y1="0" x2="1" y2="1">
      <stop offset="0" stop-color="%s"/>
      <stop offset=".55" stop-color="%s"/>
      <stop offset="1" stop-color="%s"/>
    </linearGradient>
  </defs>
  <rect width="512" height="512" rx="112" fill="url(#g)"/>
  <g fill="none" stroke="#fff" stroke-linecap="round" stroke-width="44">
    <path d="M150 210a152 152 0 0 1 152 152"/>
    <path d="M150 112a250 250 0 0 1 250 250"/>
  </g>
  <circle cx="162" cy="350" r="30" fill="#fff"/>
</svg>
`, s[0], s[1], s[2]))
}

// iconPNG rasterises the same artwork at size×size. With full set, the
// background fills the square (for "maskable" icons, which the OS crops).
func iconPNG(name string, size int, full bool) []byte {
	st := stops(name)
	img := image.NewNRGBA(image.Rect(0, 0, size, size))
	k := 512 / float64(size) // pixel → artwork units
	cov := func(d float64) float64 { return math.Max(0, math.Min(1, .5-d/k)) }
	// Distance from p to a quarter arc around (150,362) running from straight
	// up to straight right, with round caps.
	arc := func(x, y, r float64) float64 {
		dx, dy := x-150, y-362
		if dx >= 0 && dy <= 0 {
			return math.Abs(math.Hypot(dx, dy) - r)
		}
		return math.Min(math.Hypot(dx, dy+r), math.Hypot(dx-r, dy))
	}
	for py := 0; py < size; py++ {
		for px := 0; px < size; px++ {
			x, y := (float64(px)+.5)*k, (float64(py)+.5)*k
			// Background: rounded square (radius 112) with the gradient.
			bg := 1.0
			if !full {
				qx, qy := math.Max(math.Abs(x-256)-(256-112), 0), math.Max(math.Abs(y-256)-(256-112), 0)
				bg = cov(math.Hypot(qx, qy) - 112)
			}
			if bg == 0 {
				continue
			}
			t := (x + y) / 1024
			var c rgb
			if t < .55 {
				c = st[0].mix(st[1], t/.55)
			} else {
				c = st[1].mix(st[2], (t-.55)/.45)
			}
			// White mark on top.
			w := math.Max(cov(arc(x, y, 152)-22), cov(arc(x, y, 250)-22))
			w = math.Max(w, cov(math.Hypot(x-162, y-350)-30))
			c = c.mix(rgb{255, 255, 255}, w)
			img.SetNRGBA(px, py, color.NRGBA{uint8(math.Round(c.r)), uint8(math.Round(c.g)), uint8(math.Round(c.b)), uint8(math.Round(bg * 255))})
		}
	}
	var buf bytes.Buffer
	png.Encode(&buf, img)
	return buf.Bytes()
}

var iconCache sync.Map

// serveIcon handles /icons/{name}: "teal.svg", "teal-512.png", "teal-192.png",
// and "teal-maskable.png".
func serveIcon(w http.ResponseWriter, r *http.Request) {
	file := r.PathValue("name")
	if v, ok := iconCache.Load(file); ok {
		writeIcon(w, file, v.([]byte))
		return
	}
	base, ext, _ := strings.Cut(file, ".")
	accent, variant, _ := strings.Cut(base, "-")
	if _, ok := accents[accent]; !ok {
		http.NotFound(w, r)
		return
	}
	var b []byte
	switch {
	case ext == "svg" && variant == "":
		b = iconSVG(accent)
	case ext == "png" && variant == "512":
		b = iconPNG(accent, 512, false)
	case ext == "png" && variant == "192":
		b = iconPNG(accent, 192, false)
	case ext == "png" && variant == "maskable":
		b = iconPNG(accent, 512, true)
	default:
		http.NotFound(w, r)
		return
	}
	iconCache.Store(file, b)
	writeIcon(w, file, b)
}

func writeIcon(w http.ResponseWriter, file string, b []byte) {
	if strings.HasSuffix(file, ".svg") {
		w.Header().Set("Content-Type", "image/svg+xml")
	} else {
		w.Header().Set("Content-Type", "image/png")
	}
	w.Header().Set("Cache-Control", "public, max-age=604800")
	w.Write(b)
}
