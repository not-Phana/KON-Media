package main

import (
	"context"
	"flag"
	"fmt"
	"net"
	"net/http"
	"os"
	"time"
)

const appVersion = "2.0.0"

func isInstanceRunning(port int) bool {
	client := &http.Client{Timeout: 600 * time.Millisecond}
	resp, err := client.Get(fmt.Sprintf("http://127.0.0.1:%d/api/health", port))
	if err != nil {
		return false
	}
	_ = resp.Body.Close()
	return resp.StatusCode == http.StatusOK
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

	appURL := fmt.Sprintf("http://127.0.0.1:%d", *port)

	if isInstanceRunning(*port) {
		if !*background && !*noBrowser {
			openAppWindow(appURL)
		}
		return
	}

	dataDir, downloadDir := defaultPaths()
	_ = os.MkdirAll(dataDir, 0o755)
	_ = os.MkdirAll(downloadDir, 0o755)

	settings := newSettingsStore(dataDir, downloadDir)
	st := settings.Get()
	engine := newMediaEngine(dataDir, st.DownloadDir, st.MaxConcurrent)

	var httpServer *http.Server
	srv := &Server{
		engine:   engine,
		settings: settings,
		version:  appVersion,
		onQuit: func() {
			time.Sleep(150 * time.Millisecond)
			if httpServer != nil {
				ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
				defer cancel()
				_ = httpServer.Shutdown(ctx)
			}
			os.Exit(0)
		},
	}

	addr := fmt.Sprintf("127.0.0.1:%d", *port)
	ln, err := net.Listen("tcp", addr)
	if err != nil {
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

	if !*background && !*noBrowser {
		go func() {
			time.Sleep(250 * time.Millisecond)
			openAppWindow(appURL)
		}()
	}

	fmt.Printf("KON Media Windows v%s running at %s\n", appVersion, appURL)
	if err := httpServer.Serve(ln); err != nil && err != http.ErrServerClosed {
		fmt.Fprintf(os.Stderr, "server error: %v\n", err)
		os.Exit(1)
	}
}
