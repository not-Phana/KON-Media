package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"net"
	"net/http"
	"os"
	"strings"
	"time"
)

const appVersion = "3.0.0"

type healthPayload struct {
	App     string `json:"app"`
	Version string `json:"version"`
}

func checkRunningInstance(port int) (sameApp bool, version string) {
	client := &http.Client{Timeout: 600 * time.Millisecond}
	resp, err := client.Get(fmt.Sprintf("http://127.0.0.1:%d/api/health", port))
	if err != nil {
		return false, ""
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return false, ""
	}
	var p healthPayload
	if err := json.NewDecoder(resp.Body).Decode(&p); err != nil {
		return false, ""
	}
	if p.App != "KON Media" {
		return false, ""
	}
	return true, strings.TrimSpace(p.Version)
}

func requestRemoteQuit(port int) {
	client := &http.Client{Timeout: 600 * time.Millisecond}
	resp, err := client.Post(fmt.Sprintf("http://127.0.0.1:%d/api/quit", port), "application/json", nil)
	if err == nil {
		_ = resp.Body.Close()
	}
	for i := 0; i < 8; i++ {
		time.Sleep(100 * time.Millisecond)
		if ok, _ := checkRunningInstance(port); !ok {
			return
		}
	}
}

func main() {
	port := flag.Int("port", 8899, "local loopback port")
	background := flag.Bool("background", false, "run quietly in background (used by Windows startup)")
	noBrowser := flag.Bool("no-browser", false, "do not launch desktop app window")
	installStartup := flag.Bool("install-startup", false, "register KON Media to run on Windows startup and exit")
	removeStartup := flag.Bool("remove-startup", false, "remove KON Media from Windows startup and exit")
	flag.Parse()

	if *installStartup {
		if err := setStartupEnabled(true); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		fmt.Println("KON Media added to Windows startup.")
		return
	}
	if *removeStartup {
		if err := setStartupEnabled(false); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		fmt.Println("KON Media removed from Windows startup.")
		return
	}

	setAppUserModelID()
	dataDir, downloadDir := defaultPaths()
	_ = os.MkdirAll(dataDir, 0o755)
	_ = os.MkdirAll(downloadDir, 0o755)

	appURL := fmt.Sprintf("http://127.0.0.1:%d", *port)
	useFreshPort := false

	if sameApp, ver := checkRunningInstance(*port); sameApp {
		if ver == appVersion {
			if !*background && !*noBrowser {
				if !focusExistingWindow() {
					if !runNativeWindow(appURL, dataDir, nil) {
						openAppWindow(appURL)
					}
				}
			}
			return
		}
		// An older KON Media (e.g. v1.0.0 or v2.0.0) is still running on this port.
		// Never reuse an outdated UI/server: ask it to quit, or bind a fresh port.
		requestRemoteQuit(*port)
		if stillRunning, _ := checkRunningInstance(*port); stillRunning {
			useFreshPort = true
		}
	}

	settings := newSettingsStore(dataDir, downloadDir)
	st := settings.Get()
	engine := newMediaEngine(dataDir, st.DownloadDir, st.MaxConcurrent)

	var httpServer *http.Server
	shutdownAndExit := func() {
		if httpServer != nil {
			ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			defer cancel()
			_ = httpServer.Shutdown(ctx)
		}
		os.Exit(0)
	}

	srv := &Server{
		engine:   engine,
		settings: settings,
		version:  appVersion,
		onQuit: func() {
			time.Sleep(120 * time.Millisecond)
			closeNativeWindow()
			shutdownAndExit()
		},
	}

	addr := fmt.Sprintf("127.0.0.1:%d", *port)
	var ln net.Listener
	var err error
	if !useFreshPort {
		ln, err = net.Listen("tcp", addr)
	}
	if useFreshPort || err != nil {
		ln, err = net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			fmt.Fprintf(os.Stderr, "failed to bind loopback port: %v\n", err)
			os.Exit(1)
		}
		appURL = fmt.Sprintf("http://%s", ln.Addr().String())
	}

	httpServer = &http.Server{
		Handler:           srv.routes(),
		ReadHeaderTimeout: 10 * time.Second,
	}

	fmt.Printf("KON Media Windows v%s running at %s\n", appVersion, appURL)

	if *background || *noBrowser {
		if err := httpServer.Serve(ln); err != nil && err != http.ErrServerClosed {
			fmt.Fprintf(os.Stderr, "server error: %v\n", err)
			os.Exit(1)
		}
		return
	}

	// Serve local API/UI in background and run the native Win32/WebView2 window on the OS main thread.
	serverDone := make(chan error, 1)
	go func() {
		serverDone <- httpServer.Serve(ln)
	}()

	time.Sleep(100 * time.Millisecond)
	if runNativeWindow(appURL, dataDir, shutdownAndExit) {
		return
	}

	// Fallback only when WebView2 Runtime is missing on an older Windows install.
	openAppWindow(appURL)
	if err := <-serverDone; err != nil && err != http.ErrServerClosed {
		fmt.Fprintf(os.Stderr, "server error: %v\n", err)
		os.Exit(1)
	}
}
