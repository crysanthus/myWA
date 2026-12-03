//go:build windows

package main

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
	"time"
	"unsafe"
)

const mbIconError = 0x00000010

func openBrowser(url string) {
	cmd := exec.Command("rundll32", "url.dll,FileProtocolHandler", url)
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
	_ = cmd.Start()
}

func showFatalError(title, msg string) {
	if base := os.Getenv("LOCALAPPDATA"); base != "" {
		logDir := filepath.Join(base, "myWA")
		if os.MkdirAll(logDir, 0o700) == nil {
			line := fmt.Sprintf("%s [%s] %s\r\n", time.Now().Format(time.RFC3339), title, msg)
			if f, err := os.OpenFile(filepath.Join(logDir, "mywa-error.log"), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600); err == nil {
				_, _ = f.WriteString(line)
				_ = f.Close()
			}
		}
	}

	tPtr, _ := syscall.UTF16PtrFromString(title)
	mPtr, _ := syscall.UTF16PtrFromString(msg)
	proc := syscall.NewLazyDLL("user32.dll").NewProc("MessageBoxW")
	_, _, _ = proc.Call(0, uintptr(unsafe.Pointer(mPtr)), uintptr(unsafe.Pointer(tPtr)), mbIconError)
	os.Exit(1)
}
