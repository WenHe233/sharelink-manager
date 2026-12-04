package main

import (
	"context"
	"crypto/sha256"
	"embed"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io/fs"
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"time"

	"github.com/wailsapp/wails/v2"
	"github.com/wailsapp/wails/v2/pkg/options"
	"github.com/wailsapp/wails/v2/pkg/options/assetserver"
	"github.com/wailsapp/wails/v2/pkg/options/windows"
	"github.com/wailsapp/wails/v2/pkg/runtime"

	"github.com/WenHe233/sharelink-manager/internal/library"
)

//go:embed all:frontend/dist
var assets embed.FS

func main() {
	serve := flag.Bool("serve", false, "Run the local development/test UI in a browser")
	dataDir := flag.String("data-dir", "", "Use an isolated data directory")
	port := flag.Int("port", 34115, "Loopback port for --serve")
	minimized := flag.Bool("minimized", false, "Start minimized to the system tray")
	flag.Parse()
	if *dataDir == "" {
		base, err := os.UserConfigDir()
		if err != nil {
			log.Fatal(err)
		}
		*dataDir = filepath.Join(base, "sharelink-manager")
	}
	absolute, err := filepath.Abs(*dataDir)
	if err != nil {
		showStartupError(err)
		return
	}
	*dataDir = absolute
	// Explicitly selecting the default directory must share its instance lock.
	sum := sha256.Sum256([]byte(strings.ToLower(filepath.Clean(absolute))))
	instanceID := fmt.Sprintf("sharelink-manager-%x", sum[:12])
	if base, err := os.UserConfigDir(); err == nil && strings.EqualFold(absolute, filepath.Join(base, "sharelink-manager")) {
		// Keep the pre-1.1.1 lock when upgrading the default library.
		instanceID = "722d5a12-0aff-4cc9-82ad-b1d9253cac67"
	}
	app := &App{
		ready:          make(chan struct{}),
		dataDir:        *dataDir,
		startMinimized: *minimized,
	}
	if *serve {
		service, err := library.NewService(*dataDir)
		if err != nil {
			showStartupError(err)
			return
		}
		service.SetDiskSpaceChecker(DiskFreeSpace)
		service.SetEventHandler(app.handleServiceEvent)
		app.service = service
		close(app.ready)
		defer service.Close()
		if err := serveLocal(app, *port); err != nil && !errors.Is(err, http.ErrServerClosed) {
			log.Print(err)
		}
		return
	}
	defer app.shutdown()

	// Read lightweight window-state.json BEFORE wails.Run (never touches library.db!)
	winState := LoadWindowState(*dataDir)
	bgR, bgG, bgB, _ := StartupBackgroundColor(winState)
	winTheme := windows.SystemDefault
	switch winState.Theme {
	case "dark":
		winTheme = windows.Dark
	case "light":
		winTheme = windows.Light
	}
	startState := options.Normal
	if winState.Maximized && !*minimized {
		startState = options.Maximised
	}

	err = wails.Run(&options.App{
		Title:            "sharelink-manager",
		Width:            winState.Width,
		Height:           winState.Height,
		MinWidth:         MinWindowWidth,
		MinHeight:        MinWindowHeight,
		StartHidden:      *minimized,
		WindowStartState: startState,
		BackgroundColour: options.NewRGB(bgR, bgG, bgB),
		AssetServer:      &assetserver.Options{Assets: assets},
		OnStartup: func(ctx context.Context) {
			app.ctx = ctx
			app.prepareDesktop(ctx)
			if winState.HasPos && !winState.Maximized {
				runtime.WindowSetPosition(ctx, winState.X, winState.Y)
			}
			// Wails has acquired its single-instance lock before starting the database.
			// A second launch must not reset the first instance's active transfers.
			service, err := library.NewService(*dataDir)
			if err != nil {
				showStartupError(err)
				app.exitApplication()
				return
			}
			service.SetDiskSpaceChecker(DiskFreeSpace)
			service.SetEventHandler(app.handleServiceEvent)
			service.SetNotificationHandler(app.handleNotification)
			app.service = service
			app.startTray()
			if *minimized && !app.desktopState().TrayAvailable {
				app.restoreWindow()
			}
			app.startGeometryTracker(ctx)
			close(app.ready)
		},
		OnBeforeClose: app.beforeClose,
		OnShutdown:    func(context.Context) { app.shutdown() },
		Bind:          []interface{}{app},
		OnDomReady: func(ctx context.Context) {
			if app.service != nil {
				settings, err := app.service.GetSettings()
				if err == nil {
					_ = app.SetWindowTheme(settings.Theme)
					_, _ = UpdateWindowState(*dataDir, func(s *WindowState) {
						s.Theme = settings.Theme
						if settings.Density != "" {
							s.Density = settings.Density
						}
					})
				}
			}
		},
		EnableDefaultContextMenu: true,
		SingleInstanceLock: &options.SingleInstanceLock{UniqueId: instanceID, OnSecondInstanceLaunch: func(options.SecondInstanceData) {
			app.restoreWindow()
		}},
		Windows: &windows.Options{
			WebviewUserDataPath: filepath.Join(*dataDir, "webview"),
			Theme:               winTheme,
			CustomTheme: &windows.ThemeSettings{
				LightModeTitleBar: windows.RGB(250, 250, 248), LightModeTitleBarInactive: windows.RGB(250, 250, 248), LightModeTitleText: windows.RGB(35, 37, 32), LightModeTitleTextInactive: windows.RGB(100, 108, 95), LightModeBorder: windows.RGB(228, 230, 223), LightModeBorderInactive: windows.RGB(228, 230, 223),
				DarkModeTitleBar: windows.RGB(29, 36, 31), DarkModeTitleBarInactive: windows.RGB(29, 36, 31), DarkModeTitleText: windows.RGB(225, 231, 223), DarkModeTitleTextInactive: windows.RGB(153, 163, 150), DarkModeBorder: windows.RGB(53, 64, 54), DarkModeBorderInactive: windows.RGB(53, 64, 54),
			},
		},
	})
	if err != nil {
		showStartupError(err)
	}
}

func serveLocal(app *App, port int) error {
	root, err := fs.Sub(assets, "frontend/dist")
	if err != nil {
		return err
	}
	mux := http.NewServeMux()
	mux.Handle("/", http.FileServer(http.FS(root)))
	mux.HandleFunc("/api/events", app.handleSSE(port))
	mux.HandleFunc("/api/", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
		if r.Host != fmt.Sprintf("127.0.0.1:%d", port) || r.Header.Get("X-Shelf-Client") != "desktop-test" {
			http.Error(w, "Forbidden", 403)
			return
		}
		if origin := r.Header.Get("Origin"); origin != "" && origin != "http://"+r.Host {
			http.Error(w, "Forbidden", 403)
			return
		}
		if r.Method != "POST" {
			http.Error(w, "Method not allowed", 405)
			return
		}
		var args []json.RawMessage
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 2*1024*1024)).Decode(&args); err != nil {
			http.Error(w, "Invalid JSON", 400)
			return
		}
		result, callErr := app.dispatch(strings.TrimPrefix(r.URL.Path, "/api/"), args)
		if callErr != nil {
			w.WriteHeader(400)
			_ = json.NewEncoder(w).Encode(map[string]string{"error": callErr.Error()})
			return
		}
		_ = json.NewEncoder(w).Encode(result)
	})
	listener, err := net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", port))
	if err != nil {
		return err
	}
	server := &http.Server{Handler: mux, ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 15 * time.Second, IdleTimeout: 60 * time.Second}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	go func() { <-ctx.Done(); _ = server.Close() }()
	fmt.Printf("sharelink-manager: http://%s\n", listener.Addr())
	return server.Serve(listener)
}
