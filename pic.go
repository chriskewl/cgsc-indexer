package main

import (
	"bytes"
	"fmt"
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

// renderPic turns a Koala (multicolor) or Doodle (hires) picture into a
// 320 x 200 PNG for the preview.
func renderPic(d []byte) ([]byte, error) {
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
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}
