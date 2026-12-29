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

const appVersion = "7.6.0"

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
	client := &http.Client{Timeout: 800 * time.Millisecond}
	resp, err := client.Post(fmt.Sprintf("http://127.0.0.1:%d/api/quit", port), "application/json", nil)
	if err == nil {
		_ = resp.Body.Close()
	}
	for i := 0; i < 25; i++ {
		time.Sleep(100 * time.Millisecond)
		if ok, _ := checkRunningInstance(port); !ok {
			return
		}
	}
}

func main() {
	port := flag.Int("port", 8899, "local loopback port")
	background := flag.Bool("background", false, "start hidden in the Windows system tray")
	noBrowser := flag.Bool("no-browser", false, "run server headless without GUI window")
	noInstall := flag.Bool("no-install", false, "run portable without installing to Programs")
	justInstalled := flag.Bool("just-installed", false, "internal flag set after self-install handoff")
	uninstall := flag.Bool("uninstall", false, "uninstall KON Media from this computer")
	quiet := flag.Bool("quiet", false, "skip confirmation dialogs during uninstall")
	installStartup := flag.Bool("install-startup", false, "register KON Media to run on Windows startup and exit")
	removeStartup := flag.Bool("remove-startup", false, "remove KON Media from Windows startup and exit")
	flag.Parse()

	if *uninstall {
		runUninstall(*port, *quiet)
		return
	}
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

	// Permanently install KON-Media.exe into %LOCALAPPDATA%\Programs\KON Media on first run
	// (Start Menu, Desktop shortcut, Settings -> Apps -> Installed apps, auto-start on boot).
	if !*noInstall && !*noBrowser && !*justInstalled {
		if ensureInstalled(appVersion, *port, *background) {
			return
		}
	}

	dataDir, downloadDir := defaultPaths()
	_ = os.MkdirAll(dataDir, 0o755)
	_ = os.MkdirAll(downloadDir, 0o755)

	serverAddr := fmt.Sprintf("127.0.0.1:%d", *port)
	useFreshPort := false

	if sameApp, ver := checkRunningInstance(*port); sameApp {
		if ver == appVersion {
			if !*background && !*noBrowser {
				_ = focusExistingWindow()
			}
			return
		}
		// Never reuse an older v1/v2/v3/v4 server. Ask it to quit or pick a fresh port.
		requestRemoteQuit(*port)
		if stillRunning, _ := checkRunningInstance(*port); stillRunning {
			useFreshPort = true
		}
	}

	settings := newSettingsStore(dataDir, downloadDir)
	st := settings.Get()
	engine := newMediaEngine(dataDir, st.DownloadDir, st.MaxConcurrent)
	updater := newAppUpdater(dataDir, appVersion)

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
		updater:  updater,
		version:  appVersion,
		onQuit: func() {
			time.Sleep(120 * time.Millisecond)
			shutdownAndExit()
		},
	}

	var ln net.Listener
	var err error
	if !useFreshPort {
		ln, err = net.Listen("tcp", serverAddr)
	}
	if useFreshPort || err != nil {
		ln, err = net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			fmt.Fprintf(os.Stderr, "failed to bind loopback port: %v\n", err)
			os.Exit(1)
		}
		serverAddr = ln.Addr().String()
	}

	httpServer = &http.Server{
		Handler:           srv.routes(),
		ReadHeaderTimeout: 10 * time.Second,
	}

	fmt.Printf("KON Media Native v%s running at http://%s\n", appVersion, serverAddr)

	if *noBrowser {
		if err := httpServer.Serve(ln); err != nil && err != http.ErrServerClosed {
			fmt.Fprintf(os.Stderr, "server error: %v\n", err)
			os.Exit(1)
		}
		return
	}

	// Keep the built-in local HTTP server running persistently in the background.
	go func() {
		_ = httpServer.Serve(ln)
	}()

	// Run the real native Win32 desktop window + system tray on the OS main thread.
	// Closing the window hides it to the tray; only Tray -> Quit (or Quit button) stops the server.
	runNativeApp(engine, settings, updater, appVersion, serverAddr, *background, *justInstalled, shutdownAndExit)
}
