package wa

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/jpeg"
	"image/png"
	"net/http"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestSanitizeAvatarName(t *testing.T) {
	got := sanitizeAvatarName("15550001234@s.whatsapp.net")
	if got != "15550001234_s_whatsapp_net" {
		t.Fatalf("unexpected sanitized name: %q", got)
	}
}

func TestGetProfilePictureDiskCacheAndDisconnected(t *testing.T) {
	tmp := t.TempDir()
	mgr := &Manager{
		avatarsDir: filepath.Join(tmp, "avatars"),
		avatarSem:  make(chan struct{}, 3),
		noAvatar:   make(map[string]time.Time),
		avatarHTTP: &http.Client{Timeout: 2 * time.Second},
	}

	// Disconnected without cache should return ErrNoAvatar cleanly.
	_, _, err := mgr.GetProfilePicture(context.Background(), "15550001234@s.whatsapp.net")
	if !errors.Is(err, ErrNoAvatar) {
		t.Fatalf("expected ErrNoAvatar when disconnected, got %v", err)
	}

	// Cached file on disk should be served even when disconnected.
	if err := os.MkdirAll(mgr.avatarsDir, 0o700); err != nil {
		t.Fatalf("mkdir avatars: %v", err)
	}
	fakeJPG := []byte{0xFF, 0xD8, 0xFF, 0xE0, 0x00, 0x10, 'J', 'F', 'I', 'F', 0x00}
	cacheFile := filepath.Join(mgr.avatarsDir, sanitizeAvatarName("15550001234@s.whatsapp.net")+".jpg")
	if err := os.WriteFile(cacheFile, fakeJPG, 0o600); err != nil {
		t.Fatalf("write cache file: %v", err)
	}

	data, mime, err := mgr.GetProfilePicture(context.Background(), "15550001234@s.whatsapp.net")
	if err != nil {
		t.Fatalf("expected cached avatar, got err=%v", err)
	}
	if len(data) != len(fakeJPG) || mime != "image/jpeg" {
		t.Fatalf("unexpected cached avatar: len=%d mime=%q", len(data), mime)
	}
}

func TestPrepareImageForWhatsApp(t *testing.T) {
	// 1. PNG with alpha channel should transcode to JPEG with white background and produce a JPEG thumbnail.
	rgba := image.NewNRGBA(image.Rect(0, 0, 320, 200))
	for y := range 100 {
		for x := range 160 {
			rgba.Set(x, y, color.NRGBA{R: 22, G: 128, B: 75, A: 255})
		}
	}
	var pngBuf bytes.Buffer
	if err := png.Encode(&pngBuf, rgba); err != nil {
		t.Fatalf("encode png: %v", err)
	}
	outBytes, outMime, thumb, w, h, converted := prepareImageForWhatsApp(pngBuf.Bytes(), "image/png")
	if !converted || outMime != "image/jpeg" || w != 320 || h != 200 {
		t.Fatalf("unexpected png->jpeg result: converted=%v mime=%q dims=%dx%d", converted, outMime, w, h)
	}
	decoded, fmtName, err := image.Decode(bytes.NewReader(outBytes))
	if err != nil || fmtName != "jpeg" {
		t.Fatalf("output is not valid jpeg: fmt=%q err=%v", fmtName, err)
	}
	// Transparent bottom-right pixel should have been composited over white, not black.
	r, g, b, _ := decoded.At(300, 180).RGBA()
	if r < 60000 || g < 60000 || b < 60000 {
		t.Fatalf("expected white background for alpha area, got RGB=(%d,%d,%d)", r, g, b)
	}
	if _, tfmt, terr := image.Decode(bytes.NewReader(thumb)); terr != nil || tfmt != "jpeg" {
		t.Fatalf("thumbnail is not valid jpeg: fmt=%q err=%v", tfmt, terr)
	}

	// 2. Oversized JPEG (2400x1200) should scale down to 1600x800 JPEG.
	big := image.NewRGBA(image.Rect(0, 0, 2400, 1200))
	var bigBuf bytes.Buffer
	if err := jpeg.Encode(&bigBuf, big, &jpeg.Options{Quality: 70}); err != nil {
		t.Fatalf("encode big jpeg: %v", err)
	}
	outBig, bigMime, _, bw, bh, bigConv := prepareImageForWhatsApp(bigBuf.Bytes(), "image/jpeg")
	if !bigConv || bigMime != "image/jpeg" || bw != 1600 || bh != 800 || len(outBig) == 0 {
		t.Fatalf("unexpected oversized jpeg resize: conv=%v mime=%q dims=%dx%d", bigConv, bigMime, bw, bh)
	}

	// 3. Normal-sized JPEG (400x300) should preserve original JPEG bytes without re-encoding.
	small := image.NewRGBA(image.Rect(0, 0, 400, 300))
	var smallBuf bytes.Buffer
	if err := jpeg.Encode(&smallBuf, small, &jpeg.Options{Quality: 85}); err != nil {
		t.Fatalf("encode small jpeg: %v", err)
	}
	outSmall, smallMime, smallThumb, sw, sh, smallConv := prepareImageForWhatsApp(smallBuf.Bytes(), "image/jpeg")
	if smallConv || smallMime != "image/jpeg" || sw != 400 || sh != 300 || !bytes.Equal(outSmall, smallBuf.Bytes()) || len(smallThumb) == 0 {
		t.Fatalf("unexpected normal jpeg result: conv=%v mime=%q dims=%dx%d eq=%v thumbLen=%d",
			smallConv, smallMime, sw, sh, bytes.Equal(outSmall, smallBuf.Bytes()), len(smallThumb))
	}
}

func TestTraceBufferFilteringAndRingCap(t *testing.T) {
	tb := NewTraceBuffer("WARN", false)
	if tb.Level() != "WARN" {
		t.Fatalf("expected WARN, got %q", tb.Level())
	}
	waLogger := tb.Logger("WA")
	sendLogger := waLogger.Sub("Send")
	sendLogger.Debugf("debug dropped")
	sendLogger.Infof("info dropped")
	sendLogger.Warnf("warn kept")
	sendLogger.Errorf("error kept")

	entries := tb.Entries()
	if len(entries) != 2 {
		t.Fatalf("expected 2 entries under WARN, got %d", len(entries))
	}
	if entries[0].Module != "WA/Send" || entries[0].Level != "WARN" || entries[1].Level != "ERROR" {
		t.Fatalf("unexpected entries: %+v", entries)
	}

	tb.SetLevel("DEBUG")
	for i := range maxTraceEntries + 25 {
		sendLogger.Debugf("msg-%d", i)
	}
	entries = tb.Entries()
	if len(entries) != maxTraceEntries {
		t.Fatalf("expected cap %d, got %d", maxTraceEntries, len(entries))
	}
	last := entries[len(entries)-1]
	if last.Msg != fmt.Sprintf("msg-%d", maxTraceEntries+24) {
		t.Fatalf("unexpected last ring entry: %+v", last)
	}

	tb.Clear()
	if len(tb.Entries()) != 0 {
		t.Fatalf("expected empty trace after Clear()")
	}
}
