package main

import (
	"bytes"
	"encoding/binary"
	"image/png"
	"os"
	"path/filepath"
	"testing"
)

func TestGenerateAllIconFormats(t *testing.T) {
	out := t.TempDir()
	svgPath := filepath.Join("..", "..", "internal", "web", "static", "logo.svg")
	if err := generateAll(out, svgPath); err != nil {
		t.Fatalf("generateAll failed: %v", err)
	}

	// Verify 256x256 PNG decodes cleanly.
	pngBytes, err := os.ReadFile(filepath.Join(out, "mywa-256.png"))
	if err != nil {
		t.Fatalf("read png: %v", err)
	}
	cfg, err := png.DecodeConfig(bytes.NewReader(pngBytes))
	if err != nil || cfg.Width != 256 || cfg.Height != 256 {
		t.Fatalf("unexpected png config: %+v err=%v", cfg, err)
	}

	// Verify ICO header: reserved=0, type=1, count=4.
	icoBytes, err := os.ReadFile(filepath.Join(out, "mywa.ico"))
	if err != nil {
		t.Fatalf("read ico: %v", err)
	}
	if len(icoBytes) < 22 || binary.LittleEndian.Uint16(icoBytes[0:2]) != 0 || binary.LittleEndian.Uint16(icoBytes[2:4]) != 1 || binary.LittleEndian.Uint16(icoBytes[4:6]) != 4 {
		t.Fatalf("invalid ICO header")
	}

	// Verify ICNS magic and size header.
	icnsBytes, err := os.ReadFile(filepath.Join(out, "AppIcon.icns"))
	if err != nil {
		t.Fatalf("read icns: %v", err)
	}
	if len(icnsBytes) < 16 || string(icnsBytes[0:4]) != "icns" {
		t.Fatalf("invalid ICNS header")
	}
	if int(binary.BigEndian.Uint32(icnsBytes[4:8])) != len(icnsBytes) {
		t.Fatalf("ICNS length mismatch: header=%d actual=%d", binary.BigEndian.Uint32(icnsBytes[4:8]), len(icnsBytes))
	}
}
