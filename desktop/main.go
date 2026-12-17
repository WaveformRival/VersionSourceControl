// Command avcs-desktop is the desktop application of AVCS (05).
package main

import (
	"context"
	"crypto/rand"
	"embed"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"sync/atomic"

	"github.com/wailsapp/wails/v3/pkg/application"
	"github.com/wailsapp/wails/v3/pkg/events"
	"github.com/wailsapp/wails/v3/pkg/services/notifications"
	"gopkg.in/natefinch/lumberjack.v2"

	"avcs/desktop/services"
	"avcs/pkg/agentclient"
	"avcs/pkg/brand"
	"avcs/pkg/rpcproto"
)

//go:embed all:frontend/dist
var assets embed.FS

// singleInstanceID makes a second start show the window of the first.
const singleInstanceID = "com.avcs.desktop"

func init() {
	// The registered events are typed in the generated bindings.
	application.RegisterEvent[services.AgentEvent](services.EventAgent)
	application.RegisterEvent[application.Void](services.EventReconnected)
	application.RegisterEvent[openWorkspace](eventOpenWorkspace)
}

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func run() error {
	// The elevated copy of the plugin into an engine runs without a window (05 §11).
	if len(os.Args) > 1 && os.Args[1] == services.InstallPluginFlag {
		return services.RunInstallPlugin(os.Args[1:])
	}
	dataDir, err := dataDirectory()
	if err != nil {
		return err
	}
	logDir := filepath.Join(dataDir, "logs")
	logFile := &lumberjack.Logger{Filename: filepath.Join(logDir, "desktop.log"), MaxSize: 10, MaxBackups: 3}
	defer func() { _ = logFile.Close() }() // the process ends, there is nobody to tell
	// Info and above only: at Debug Wails logs the arguments of every call of
	// the frontend, a password among them.
	log := slog.New(slog.NewJSONHandler(logFile, &slog.HandlerOptions{Level: slog.LevelInfo})).With("component", "desktop")

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	var app *application.App
	var window *application.WebviewWindow
	var tray *services.Tray
	agent := services.NewAgentService(services.AgentDeps{
		Ensure: agentclient.Ensure,
		Dial:   agentclient.Dial,
		Emit: func(name string, data any) {
			tray.Observe(name, data)
			if data == nil {
				app.Event.Emit(name)
				return
			}
			app.Event.Emit(name, data)
		},
		Log: log,
	})
	settingsPath := filepath.Join(dataDir, "desktop.json")
	var relabel func(services.UISettings)
	system := services.NewSystemService(dialogs{app: func() *application.App { return app }}, agent, dataDir,
		func(s services.UISettings) { relabel(s) }, log)
	ue := services.NewUEPluginService(services.SystemUEDeps(log))

	notes := &notifier{service: notifications.New(), log: log}

	app = application.New(application.Options{
		Name:     "AVCS",
		Logger:   log,
		LogLevel: slog.LevelInfo,
		Services: []application.Service{
			application.NewService(agent), application.NewService(system), application.NewService(ue),
			application.NewService(notes),
		},
		Assets: application.AssetOptions{Handler: application.AssetFileServerFS(assets)},
		SingleInstance: &application.SingleInstanceOptions{
			UniqueID: singleInstanceID,
			OnSecondInstanceLaunch: func(application.SecondInstanceData) {
				if window != nil {
					showWindow(window)
				}
			},
		},
	})
	window = app.Window.NewWithOptions(application.WebviewWindowOptions{
		Title: brand.ProductName,
		Width: 1280, Height: 800, MinWidth: 1024, MinHeight: 640,
		URL: "/",
	})

	// «Выход» must not be turned into hiding by the hook of the closing window.
	var quitting atomic.Bool
	quit := func() {
		quitting.Store(true)
		app.Quit()
	}
	window.RegisterHook(events.Common.WindowClosing, func(event *application.WindowEvent) {
		settings, err := services.ReadUISettings(settingsPath)
		if err != nil {
			log.Warn("cannot read the settings", "error", err)
		}
		// A window that is not kept closes, and with the last window the
		// application ends.
		if quitting.Load() || !settings.MinimizeToTray {
			return
		}
		window.Hide()
		event.Cancel()
	})

	setState, setLanguage, err := addTray(ctx, app, window, func() *services.Tray { return tray }, quit, log)
	if err != nil {
		return err
	}
	relabel = func(s services.UISettings) { setLanguage(services.Language(s)) }
	relabel(system.UISettings())
	tray = services.NewTray(services.TrayDeps{
		Agent:    agent,
		SetState: setState,
		Notify:   func(n rpcproto.Notification) { notes.show(rand.Text(), n) },
		Log:      log,
	})
	notes.service.OnNotificationResponse(openFromNotification(app, window, log))
	app.Event.OnApplicationEvent(events.Common.ApplicationStarted, func(*application.ApplicationEvent) {
		go tray.Run(ctx)
	})

	log.Info("started", "version", brand.Version)
	return app.Run()
}

// dataDirectory is the folder of the client: desktop.json and, next to the
// logs of the agent, the log (07).
func dataDirectory() (string, error) {
	if home := os.Getenv(rpcproto.EnvAgentHome); home != "" {
		return home, nil
	}
	local := os.Getenv("LOCALAPPDATA")
	if local == "" {
		return "", fmt.Errorf("LOCALAPPDATA is not set")
	}
	return filepath.Join(local, brand.ClientDataDirName), nil
}

// dialogs are the file dialogs of Wails.
type dialogs struct{ app func() *application.App }

func (d dialogs) PickFolder(title string) (string, error) {
	return d.app().Dialog.OpenFile().CanChooseDirectories(true).CanChooseFiles(false).SetTitle(title).PromptForSingleSelection()
}

func (d dialogs) PickSaveFile(defaultName string) (string, error) {
	return d.app().Dialog.SaveFile().SetFilename(defaultName).PromptForSingleSelection()
}
