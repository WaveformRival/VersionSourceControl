// Command avcs-desktop is the desktop application of AVCS (05).
package main

import (
	"embed"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"

	"github.com/wailsapp/wails/v3/pkg/application"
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
}

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func run() error {
	logDir, err := logDirectory()
	if err != nil {
		return err
	}
	logFile := &lumberjack.Logger{Filename: filepath.Join(logDir, "desktop.log"), MaxSize: 10, MaxBackups: 3}
	defer func() { _ = logFile.Close() }() // the process ends, there is nobody to tell
	// Info and above only: at Debug Wails logs the arguments of every call of
	// the frontend, a password among them.
	log := slog.New(slog.NewJSONHandler(logFile, &slog.HandlerOptions{Level: slog.LevelInfo})).With("component", "desktop")

	var app *application.App
	var window *application.WebviewWindow
	agent := services.NewAgentService(services.AgentDeps{
		Ensure: agentclient.Ensure,
		Dial:   agentclient.Dial,
		Emit: func(name string, data any) {
			if data == nil {
				app.Event.Emit(name)
				return
			}
			app.Event.Emit(name, data)
		},
		Log: log,
	})
	system := services.NewSystemService(dialogs{app: func() *application.App { return app }}, agent, logDir, log)

	app = application.New(application.Options{
		Name:     "AVCS",
		Logger:   log,
		LogLevel: slog.LevelInfo,
		Services: []application.Service{application.NewService(agent), application.NewService(system)},
		Assets:   application.AssetOptions{Handler: application.AssetFileServerFS(assets)},
		SingleInstance: &application.SingleInstanceOptions{
			UniqueID: singleInstanceID,
			OnSecondInstanceLaunch: func(application.SecondInstanceData) {
				if window != nil {
					window.Restore()
					window.Show()
					window.Focus()
				}
			},
		},
	})
	window = app.Window.NewWithOptions(application.WebviewWindowOptions{
		Title: brand.ProductName,
		Width: 1280, Height: 800, MinWidth: 1024, MinHeight: 640,
		URL: "/",
	})

	log.Info("started", "version", brand.Version)
	return app.Run()
}

// logDirectory is the folder of the logs of the client (07: next to the logs of the agent).
func logDirectory() (string, error) {
	home := os.Getenv(rpcproto.EnvAgentHome)
	if home == "" {
		local := os.Getenv("LOCALAPPDATA")
		if local == "" {
			return "", fmt.Errorf("LOCALAPPDATA is not set")
		}
		home = filepath.Join(local, brand.ClientDataDirName)
	}
	return filepath.Join(home, "logs"), nil
}

// dialogs are the file dialogs of Wails.
type dialogs struct{ app func() *application.App }

func (d dialogs) PickFolder(title string) (string, error) {
	return d.app().Dialog.OpenFile().CanChooseDirectories(true).CanChooseFiles(false).SetTitle(title).PromptForSingleSelection()
}

func (d dialogs) PickSaveFile(defaultName string) (string, error) {
	return d.app().Dialog.SaveFile().SetFilename(defaultName).PromptForSingleSelection()
}
