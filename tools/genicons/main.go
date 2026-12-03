package main

import (
	"bytes"
	"encoding/binary"
	"flag"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"log"
	"math"
	"os"
	"path/filepath"
)

func main() {
	outDir := flag.String("out", "assets/icons", "Output directory for generated icons")
	svgSrc := flag.String("svg", "internal/web/static/logo.svg", "Source SVG logo to copy alongside generated icons")
	flag.Parse()

	if err := generateAll(*outDir, *svgSrc); err != nil {
		log.Fatalf("genicons: %v", err)
	}
	fmt.Printf("Generated icons in %s\n", *outDir)
}

func generateAll(outDir, svgSrc string) error {
	if err := os.MkdirAll(outDir, 0o755); err != nil {
		return err
	}
	if svgData, err := os.ReadFile(svgSrc); err == nil {
		if err := os.WriteFile(filepath.Join(outDir, "mywa.svg"), svgData, 0o644); err != nil {
			return err
		}
	}

	sizesNeeded := []int{16, 32, 48, 128, 256, 512}
	pngs := make(map[int][]byte, len(sizesNeeded))
	for _, sz := range sizesNeeded {
		img := renderIcon(sz)
		var buf bytes.Buffer
		if err := png.Encode(&buf, img); err != nil {
			return fmt.Errorf("encode %dx%d png: %w", sz, sz, err)
		}
		pngs[sz] = buf.Bytes()
	}

	if err := os.WriteFile(filepath.Join(outDir, "mywa-256.png"), pngs[256], 0o644); err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(outDir, "mywa-512.png"), pngs[512], 0o644); err != nil {
		return err
	}
	if err := writeICO(filepath.Join(outDir, "mywa.ico"), [][]byte{pngs[16], pngs[32], pngs[48], pngs[256]}, []int{16, 32, 48, 256}); err != nil {
		return err
	}
	if err := writeICNS(filepath.Join(outDir, "AppIcon.icns"), map[string][]byte{
		"ic07": pngs[128],
		"ic08": pngs[256],
		"ic09": pngs[512],
	}); err != nil {
		return err
	}
	return nil
}

// renderIcon renders the 64x64 myWA emblem at size x size with 4x supersampling.
func renderIcon(size int) *image.NRGBA {
	const ss = 4
	img := image.NewNRGBA(image.Rect(0, 0, size, size))

	type pt struct{ x, y float64 }
	wPts := []pt{{17.5, 23.5}, {24.0, 41.5}, {32.0, 28.0}, {40.0, 41.5}, {46.5, 23.5}}
	const strokeR = 2.6

	for py := 0; py < size; py++ {
		for px := 0; px < size; px++ {
			var rSum, gSum, bSum, aSum float64
			for sy := 0; sy < ss; sy++ {
				for sx := 0; sx < ss; sx++ {
					u := (float64(px) + (float64(sx)+0.5)/float64(ss)) * 64.0 / float64(size)
					v := (float64(py) + (float64(sy)+0.5)/float64(ss)) * 64.0 / float64(size)

					if !inBubble(u, v) {
						continue
					}

					// Base emerald-to-teal gradient (#25D366 -> #128C7E -> #0D6B57)
					t := clamp01(((u-5.12)*0.84 + (v-2.56)*0.92) / (53.76*0.84 + 58.88*0.92))
					cr, cg, cb := bubbleGradient(t)

					// Subtle top sheen ellipse (cx=32, cy=11, rx=28, ry=15)
					ex := (u - 32.0) / 28.0
					ey := (v - 11.0) / 15.0
					if ex*ex+ey*ey <= 1.0 {
						sheenA := 0.26 * (1.0 - clamp01((v+4.0)/30.0))
						cr = lerp(cr, 255, sheenA)
						cg = lerp(cg, 255, sheenA)
						cb = lerp(cb, 255, sheenA)
					}

					// White W monogram
					onW := false
					for i := 0; i < len(wPts)-1; i++ {
						if distToSegment(u, v, wPts[i].x, wPts[i].y, wPts[i+1].x, wPts[i+1].y) <= strokeR {
							onW = true
							break
						}
					}
					if onW {
						cr, cg, cb = 255, 255, 255
					}

					// Golden 4-point sparkle (#FFD166) centered at (49.5, 16.5)
					if inSparkle(u-49.5, v-16.5, 6.0) {
						cr, cg, cb = 255, 209, 102
					}

					rSum += cr
					gSum += cg
					bSum += cb
					aSum += 255
				}
			}
			n := float64(ss * ss)
			a := aSum / n
			if a <= 0.5 {
				continue
			}
			img.SetNRGBA(px, py, color.NRGBA{
				R: uint8(clamp255(rSum / aSum * 255)),
				G: uint8(clamp255(gSum / aSum * 255)),
				B: uint8(clamp255(bSum / aSum * 255)),
				A: uint8(clamp255(a)),
			})
		}
	}
	return img
}

func inBubble(x, y float64) bool {
	// Rounded squircle: x in [6,58], y in [8,55], corner radius 12
	if x >= 6 && x <= 58 && y >= 8 && y <= 55 {
		cx := clamp(x, 18, 46)
		cy := clamp(y, 20, 43)
		dx, dy := x-cx, y-cy
		if dx*dx+dy*dy <= 12.0*12.0 {
			return true
		}
	}
	// Smooth bottom-left speech tail
	return pointInTriangle(x, y, 6.2, 42.0, 7.5, 57.5, 20.5, 54.6)
}

func inSparkle(dx, dy, radius float64) bool {
	ax := math.Abs(dx) / radius
	ay := math.Abs(dy) / radius
	if ax > 1.0 || ay > 1.0 {
		return false
	}
	return math.Pow(ax, 0.52)+math.Pow(ay, 0.52) <= 1.0
}

func bubbleGradient(t float64) (float64, float64, float64) {
	if t <= 0.52 {
		u := t / 0.52
		return lerp(37, 18, u), lerp(211, 140, u), lerp(102, 126, u)
	}
	u := (t - 0.52) / 0.48
	return lerp(18, 13, u), lerp(140, 107, u), lerp(126, 87, u)
}

func distToSegment(px, py, ax, ay, bx, by float64) float64 {
	dx, dy := bx-ax, by-ay
	lenSq := dx*dx + dy*dy
	if lenSq == 0 {
		return math.Hypot(px-ax, py-ay)
	}
	t := clamp01(((px-ax)*dx + (py-ay)*dy) / lenSq)
	return math.Hypot(px-(ax+t*dx), py-(ay+t*dy))
}

func pointInTriangle(px, py, ax, ay, bx, by, cx, cy float64) bool {
	s1 := (px-bx)*(ay-by) - (ax-bx)*(py-by)
	s2 := (px-cx)*(by-cy) - (bx-cx)*(py-cy)
	s3 := (px-ax)*(cy-ay) - (cx-ax)*(py-ay)
	hasNeg := s1 < 0 || s2 < 0 || s3 < 0
	hasPos := s1 > 0 || s2 > 0 || s3 > 0
	return !(hasNeg && hasPos)
}

func writeICO(path string, images [][]byte, dims []int) error {
	var buf bytes.Buffer
	// ICONDIR header: reserved=0, type=1 (icon), count
	_ = binary.Write(&buf, binary.LittleEndian, uint16(0))
	_ = binary.Write(&buf, binary.LittleEndian, uint16(1))
	_ = binary.Write(&buf, binary.LittleEndian, uint16(len(images)))

	offset := 6 + 16*len(images)
	for i, imgBytes := range images {
		dim := dims[i]
		wByte := byte(dim)
		if dim >= 256 {
			wByte = 0
		}
		buf.WriteByte(wByte)
		buf.WriteByte(wByte)
		buf.WriteByte(0) // palette
		buf.WriteByte(0) // reserved
		_ = binary.Write(&buf, binary.LittleEndian, uint16(1))
		_ = binary.Write(&buf, binary.LittleEndian, uint16(32))
		_ = binary.Write(&buf, binary.LittleEndian, uint32(len(imgBytes)))
		_ = binary.Write(&buf, binary.LittleEndian, uint32(offset))
		offset += len(imgBytes)
	}
	for _, imgBytes := range images {
		buf.Write(imgBytes)
	}
	return os.WriteFile(path, buf.Bytes(), 0o644)
}

func writeICNS(path string, chunks map[string][]byte) error {
	order := []string{"ic07", "ic08", "ic09"}
	totalSize := 8
	for _, tag := range order {
		if data, ok := chunks[tag]; ok {
			totalSize += 8 + len(data)
		}
	}
	var buf bytes.Buffer
	buf.WriteString("icns")
	_ = binary.Write(&buf, binary.BigEndian, uint32(totalSize))
	for _, tag := range order {
		data, ok := chunks[tag]
		if !ok {
			continue
		}
		buf.WriteString(tag)
		_ = binary.Write(&buf, binary.BigEndian, uint32(8+len(data)))
		buf.Write(data)
	}
	return os.WriteFile(path, buf.Bytes(), 0o644)
}

func clamp(v, lo, hi float64) float64 {
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}

func clamp01(v float64) float64 { return clamp(v, 0, 1) }

func clamp255(v float64) float64 { return math.Round(clamp(v, 0, 255)) }

func lerp(a, b, t float64) float64 { return a + (b-a)*t }
