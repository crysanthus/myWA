package main

import (
	"context"
	"flag"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"time"

	"mywa/internal/db"
	"mywa/internal/gemini"
	"mywa/internal/scheduler"
	"mywa/internal/wa"
	"mywa/internal/web"
)

func main() {
	port := flag.Int("port", 8765, "Localhost HTTP port to bind")
	dataOverride := flag.String("data", "", "Override portable data directory (defaults to ./data next to executable)")
	noOpen := flag.Bool("no-open", false, "Do not automatically open the browser")
	keepAlive := flag.Bool("keep-alive", false, "Keep running after all browser tabs are closed")
	debugMode := flag.Bool("debug", false, "Enable verbose whatsmeow protocol debug tracing")
	flag.Parse()

	addr := fmt.Sprintf("127.0.0.1:%d", *port)
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		// If myWA is already running on this port (e.g. double-clicked again from file manager),
		// focus/re-open the browser tab and exit cleanly without touching SQLite locks.
		existingURL := fmt.Sprintf("http://%s/", addr)
		if isExistingMyWA(existingURL + "api/status") {
			if !*noOpen {
				openBrowser(existingURL)
				time.Sleep(200 * time.Millisecond)
			}
			return
		}
		showFatalError("myWA Startup Error", fmt.Sprintf("Could not bind %s: %v", addr, err))
	}
	defer ln.Close()

	dataDir, err := resolveDataDir(*dataOverride)
	if err != nil {
		showFatalError("myWA Startup Error", fmt.Sprintf("Could not resolve data directory: %v", err))
	}
	mediaDir := filepath.Join(dataDir, "media")
	if err := os.MkdirAll(mediaDir, 0o700); err != nil {
		showFatalError("myWA Startup Error", fmt.Sprintf("Could not create media directory: %v", err))
	}

	appStore, err := db.Open(filepath.Join(dataDir, "mywa.db"))
	if err != nil {
		showFatalError("myWA Startup Error", fmt.Sprintf("Could not open mywa.db: %v", err))
	}
	defer appStore.Close()

	waMgr, err := wa.NewManager(filepath.Join(dataDir, "session.db"))
	if err != nil {
		showFatalError("myWA Startup Error", fmt.Sprintf("Could not initialize WhatsApp client: %v", err))
	}
	defer waMgr.Close()
	if *debugMode {
		waMgr.SetTraceLevel("DEBUG", true)
		fmt.Println("whatsmeow DEBUG protocol tracing enabled")
	}
	waMgr.AutoConnectIfPaired(context.Background())

	geminiCli := gemini.NewClient(appStore, mediaDir)
	runner := scheduler.NewRunner(waMgr, appStore)

	srv, err := web.NewServer(appStore, waMgr, geminiCli, runner, dataDir, mediaDir)
	if err != nil {
		showFatalError("myWA Startup Error", fmt.Sprintf("Could not initialize web server: %v", err))
	}

	shutdownReq := make(chan struct{}, 1)
	grace := 4 * time.Second
	if *keepAlive {
		grace = 0
	}
	srv.SetShutdownHook(grace, func() {
		select {
		case shutdownReq <- struct{}{}:
		default:
		}
	})

	url := fmt.Sprintf("http://%s/", ln.Addr().String())
	fmt.Printf("myWA running at %s\n", url)
	fmt.Printf("Portable data directory: %s\n", dataDir)

	httpServer := &http.Server{
		Handler:           srv.Handler(),
		ReadHeaderTimeout: 10 * time.Second,
	}

	if !*noOpen {
		go func() {
			time.Sleep(250 * time.Millisecond)
			openBrowser(url)
		}()
	}

	errCh := make(chan error, 1)
	go func() {
		if err := httpServer.Serve(ln); err != nil && err != http.ErrServerClosed {
			errCh <- err
		}
	}()

	sigCh := make(chan os.Signal, 1)
	signal.Notify(sigCh, syscall.SIGINT, syscall.SIGTERM)

	select {
	case <-sigCh:
		fmt.Println("\nShutting down myWA...")
	case <-shutdownReq:
		fmt.Println("\nBrowser tab closed — shutting down myWA...")
	case err := <-errCh:
		showFatalError("myWA Server Error", fmt.Sprintf("HTTP server failed: %v", err))
	}

	_ = runner.Abort()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_ = httpServer.Shutdown(ctx)
}

func isExistingMyWA(statusURL string) bool {
	cli := &http.Client{Timeout: 1 * time.Second}
	resp, err := cli.Get(statusURL)
	if err != nil {
		return false
	}
	defer resp.Body.Close()
	return resp.StatusCode == http.StatusOK
}

func isInTempDir(dir, tempDir string) bool {
	cleanDir := filepath.Clean(dir)
	cleanTemp := filepath.Clean(tempDir)
	if runtime.GOOS == "windows" {
		return strings.HasPrefix(strings.ToLower(cleanDir), strings.ToLower(cleanTemp))
	}
	return strings.HasPrefix(cleanDir, cleanTemp)
}

func resolveDataDir(override string) (string, error) {
	if strings.TrimSpace(override) != "" {
		return filepath.Abs(override)
	}
	exe, err := os.Executable()
	if err == nil {
		exeDir := filepath.Dir(exe)
		// When running via `go run` or from an extracted Temp/ZIP preview, avoid storing persistent user data in Temp.
		if !isInTempDir(exeDir, os.TempDir()) {
			slashDir := filepath.ToSlash(exeDir)
			if strings.HasSuffix(slashDir, ".app/Contents/MacOS") {
				bundleParent := filepath.Dir(filepath.Dir(filepath.Dir(exeDir)))
				if isDirWritable(bundleParent) {
					return filepath.Join(bundleParent, "myWA-data"), nil
				}
				return userConfigDataDir()
			}
			if isDirWritable(exeDir) {
				return filepath.Join(exeDir, "data"), nil
			}
			return userConfigDataDir()
		}
		// If running outside a Go source checkout (e.g. Windows ZIP Temp preview), use per-user AppData instead of Temp.
		if _, statErr := os.Stat("go.mod"); statErr != nil {
			if cfgDir, cfgErr := userConfigDataDir(); cfgErr == nil {
				return cfgDir, nil
			}
		}
	}
	cwd, err := os.Getwd()
	if err != nil {
		return "", err
	}
	return filepath.Join(cwd, "data"), nil
}

func isDirWritable(dir string) bool {
	f, err := os.CreateTemp(dir, ".mywa-write-test-*")
	if err != nil {
		return false
	}
	name := f.Name()
	_ = f.Close()
	_ = os.Remove(name)
	return true
}

func userConfigDataDir() (string, error) {
	cfgDir, err := os.UserConfigDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(cfgDir, "myWA"), nil
}
