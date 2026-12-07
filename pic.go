package main

import (
	"bytes"
	"fmt"
	"strings"
	"image"
	"image/color"
	"image/png"
)

// C64 colors (Pepto's palette)
var c64Palette = [16]color.RGBA{
	{0x00, 0x00, 0x00, 255}, {0xFF, 0xFF, 0xFF, 255}, {0x68, 0x37, 0x2B, 255}, {0x70, 0xA4, 0xB2, 255},
	{0x6F, 0x3D, 0x86, 255}, {0x58, 0x8D, 0x43, 255}, {0x35, 0x28, 0x79, 255}, {0xB8, 0xC7, 0x6F, 255},
	{0x6F, 0x4F, 0x25, 255}, {0x43, 0x39, 0x00, 255}, {0x9A, 0x67, 0x59, 255}, {0x44, 0x44, 0x44, 255},
	{0x6C, 0x6C, 0x6C, 255}, {0x9A, 0xD2, 0x84, 255}, {0x6C, 0x5E, 0xB5, 255}, {0x95, 0x95, 0x95, 255},
}

const (
	koalaSize  = 10003 // load address $6000 + bitmap, screen, color, background
	doodleSize = 9218  // load address $5C00 + screen (1024) + bitmap (8192)
)

// unpackRLE undoes the GG / JJ packing used by .pgg and .pjj files (and a few
// .pic files): $FE, value, count (0 = 256); anything else is itself.
func unpackRLE(d []byte) []byte {
	out := make([]byte, 0, 10240)
	out = append(out, d[0], d[1])
	for i := 2; i < len(d); {
		if d[i] == 0xFE && i+2 < len(d) {
			n := int(d[i+2])
			if n == 0 {
				n = 256
			}
			for k := 0; k < n; k++ {
				out = append(out, d[i+1])
			}
			i += 3
			continue
		}
		out = append(out, d[i])
		i++
	}
	return out
}

func fitTo(d []byte, size int) []byte {
	out := make([]byte, size)
	copy(out, d)
	return out
}

// decodePicture reads a CGSC picture (.pic, .pgg or .pjj) and returns its PI
// type (1 Koala, 2 Doodle) and the picture as a standard Koala (10,003 bytes)
// or Doodle (9,218 bytes) file, as the .SAX PI section holds it. The load
// address tells the two apart; padding left by disk copies is dropped.
func decodePicture(d []byte, ext string) (int, []byte, error) {
	if len(d) < 16 {
		return 0, nil, fmt.Errorf("too short to be a picture")
	}
	ext = strings.ToLower(ext)
	load := int(d[0]) | int(d[1])<<8
	switch {
	case load == 0x6000 || (load != 0x5C00 && len(d) == koalaSize):
		if ext != ".pgg" && len(d) >= koalaSize-1 {
			return 1, fitTo(d, koalaSize), nil
		}
		if u := unpackRLE(d); len(u) >= koalaSize-1 && len(u) <= koalaSize+256 {
			return 1, fitTo(u, koalaSize), nil
		}
	case load == 0x5C00 || len(d) == doodleSize:
		if ext != ".pjj" && len(d) >= 2+1024+8000-1 {
			return 2, fitTo(d, doodleSize), nil
		}
		if u := unpackRLE(d); len(u) >= 2+1024+8000 && len(u) <= doodleSize+256 {
			return 2, fitTo(u, doodleSize), nil
		}
	}
	return 0, nil, fmt.Errorf("not a Koala or Doodle picture (%d bytes, loads at $%04X)", len(d), load)
}

// renderPic turns a Koala (multicolor) or Doodle (hires) picture, as
// decodePicture returns it, into a 320 x 200 PNG for the preview.
func renderPic(d []byte) ([]byte, error) {
	img, err := picImage(d)
	if err != nil {
		return nil, err
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// picImage draws a Koala or Doodle picture (as decodePicture returns it) at
// 320 x 200.
func picImage(d []byte) (*image.RGBA, error) {
	img := image.NewRGBA(image.Rect(0, 0, 320, 200))
	switch len(d) {
	case 10003: // Koala: bitmap, screen, color, background
		bm, scr, col, bg := d[2:8002], d[8002:9002], d[9002:10002], d[10002]
		for cy := 0; cy < 25; cy++ {
			for cx := 0; cx < 40; cx++ {
				cell := cy*40 + cx
				for row := 0; row < 8; row++ {
					b := bm[cell*8+row]
					for px := 0; px < 4; px++ {
						bits := (b >> uint(6-px*2)) & 3
						var c byte
						switch bits {
						case 0:
							c = bg & 15
						case 1:
							c = scr[cell] >> 4
						case 2:
							c = scr[cell] & 15
						case 3:
							c = col[cell] & 15
						}
						x, y := cx*8+px*2, cy*8+row
						img.SetRGBA(x, y, c64Palette[c])
						img.SetRGBA(x+1, y, c64Palette[c])
					}
				}
			}
		}
	case 9218: // Doodle: screen (1024), then bitmap
		scr, bm := d[2:1026], d[1026:9218]
		for cy := 0; cy < 25; cy++ {
			for cx := 0; cx < 40; cx++ {
				cell := cy*40 + cx
				for row := 0; row < 8; row++ {
					b := bm[cell*8+row]
					for px := 0; px < 8; px++ {
						c := scr[cell] & 15
						if b&(0x80>>uint(px)) != 0 {
							c = scr[cell] >> 4
						}
						img.SetRGBA(cx*8+px, cy*8+row, c64Palette[c])
					}
				}
			}
		}
	default:
		return nil, fmt.Errorf("not a Koala or Doodle picture (%d bytes)", len(d))
	}
	return img, nil
}

// Crop values, as the .SAX PI section's crop byte: where players that show
// square album art take the 200 x 200 square from.
const (
	CropMiddle = 0
	CropLeft   = 1
	CropRight  = 2
)

// cropStart is where each crop's square begins on the 320-wide screen.
var cropStart = map[int]int{CropLeft: 0, CropMiddle: 60, CropRight: 120}

// autoCrop picks the square that holds the most of the drawing: pixels that
// differ from the background (the picture's most common color), with edges
// counting extra. The middle wins unless a side holds clearly more.
func autoCrop(d []byte) int {
	img, err := picImage(d)
	if err != nil {
		return CropMiddle
	}
	count := map[[3]uint8]int{}
	for y := 0; y < 200; y++ {
		for x := 0; x < 320; x++ {
			c := img.RGBAAt(x, y)
			count[[3]uint8{c.R, c.G, c.B}]++
		}
	}
	var bg [3]uint8
	best := -1
	for c, n := range count {
		if n > best {
			bg, best = c, n
		}
	}
	col := make([]float64, 320)
	for x := 0; x < 320; x++ {
		for y := 0; y < 200; y++ {
			c := img.RGBAAt(x, y)
			k := [3]uint8{c.R, c.G, c.B}
			if k != bg {
				col[x]++
			}
			if x > 0 {
				p := img.RGBAAt(x-1, y)
				if p != c {
					col[x] += 2 // detail
				}
			}
		}
	}
	sum := func(from int) float64 {
		t := 0.0
		for x := from; x < from+200; x++ {
			t += col[x]
		}
		return t
	}
	mid, left, right := sum(cropStart[CropMiddle]), sum(cropStart[CropLeft]), sum(cropStart[CropRight])
	switch {
	case left > mid*1.12 && left >= right:
		return CropLeft
	case right > mid*1.12 && right > left:
		return CropRight
	}
	return CropMiddle
}
