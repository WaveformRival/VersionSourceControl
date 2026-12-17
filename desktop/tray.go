package main

import (
	"context"
	_ "embed"
	"fmt"
	"log/slog"
	"sync"

	"github.com/wailsapp/wails/v3/pkg/application"
	"github.com/wailsapp/wails/v3/pkg/services/notifications"

	"avcs/desktop/services"
	"avcs/pkg/brand"
	"avcs/pkg/rpcproto"
)

//go:embed build/appicon.png
var appIcon []byte

// eventOpenWorkspace asks the frontend to show a working copy (05 §10).
const eventOpenWorkspace = "desktop:open-workspace"

// openWorkspace is the body of eventOpenWorkspace.
type openWorkspace struct {
	WorkspaceID string `json:"workspace_id"`
}

// trayTexts are the texts of the native menu and tooltips in one language.
type trayTexts struct {
	open, receive, quit, stop string
	tooltips                  map[services.TrayState]string
}

var texts = map[string]trayTexts{ //nolint:gochecknoglobals // a constant table
	"ru": {
		open: "Открыть " + brand.ProductName, receive: "Получить последнее во всех рабочих копиях",
		quit: "Выход", stop: "Остановить агент и выйти",
		tooltips: map[services.TrayState]string{
			services.TrayNormal:   brand.ProductName,
			services.TrayIncoming: brand.ProductName + " — есть входящие изменения",
			services.TrayError:    brand.ProductName + " — нет связи с сервером",
			services.TraySyncing:  brand.ProductName + " — идёт синхронизация",
		},
	},
	"en": {
		open: "Open " + brand.ProductName, receive: "Get latest in every working copy",
		quit: "Quit", stop: "Stop the agent and quit",
		tooltips: map[services.TrayState]string{
			services.TrayNormal:   brand.ProductName,
			services.TrayIncoming: brand.ProductName + " — there are incoming changes",
			services.TrayError:    brand.ProductName + " — no connection to the server",
			services.TraySyncing:  brand.ProductName + " — synchronizing",
		},
	},
}

// notifier shows the notifications of Windows. The application works without
// them when the service of Wails does not start.
type notifier struct {
	service *notifications.NotificationService
	ready   bool
	log     *slog.Logger
}

// ServiceName is the name of the service in the log of Wails.
func (n *notifier) ServiceName() string { return "avcs/notifications" }

// ServiceStartup registers the application for notifications.
func (n *notifier) ServiceStartup(ctx context.Context, options application.ServiceOptions) error {
	if err := n.service.ServiceStartup(ctx, options); err != nil {
		n.log.Warn("notifications are not available", "error", err)
		return nil
	}
	n.ready = true
	return nil
}

// ServiceShutdown ends the service of Wails.
func (n *notifier) ServiceShutdown() error {
	if !n.ready {
		return nil
	}
	return n.service.ServiceShutdown()
}

func (n *notifier) show(id string, note rpcproto.Notification) {
	if !n.ready {
		return
	}
	err := n.service.SendNotification(notifications.NotificationOptions{
		ID: id, Title: note.Title, Body: note.Text,
		Data: map[string]any{"workspace_id": note.WorkspaceID},
	})
	if err != nil {
		n.log.Warn("cannot show a notification", "kind", note.Kind, "error", err)
	}
}

// showWindow brings the window back from the tray or from behind.
func showWindow(window *application.WebviewWindow) {
	window.Show()
	window.Restore()
	window.Focus()
}

// openFromNotification shows the working copy of the clicked notification.
func openFromNotification(app *application.App, window *application.WebviewWindow, log *slog.Logger) func(notifications.NotificationResult) {
	return func(result notifications.NotificationResult) {
		if result.Error != nil {
			log.Warn("cannot read the click of a notification", "error", result.Error)
			return
		}
		showWindow(window)
		if id, ok := result.Response.UserInfo["workspace_id"].(string); ok && id != "" {
			app.Event.Emit(eventOpenWorkspace, openWorkspace{WorkspaceID: id})
		}
	}
}

// addTray creates the icon of the notification area with its menu and returns
// the functions that show a state on it and change the language of its texts.
func addTray(ctx context.Context, app *application.App, window *application.WebviewWindow,
	tray func() *services.Tray, quit func(), log *slog.Logger,
) (func(services.TrayState), func(string), error) {
	icons, err := services.TrayIcons(appIcon)
	if err != nil {
		return nil, nil, fmt.Errorf("make the icons of the tray: %w", err)
	}
	icon := app.SystemTray.New()
	menu := app.NewMenu()
	openItem := menu.Add("")
	openItem.OnClick(func(*application.Context) { showWindow(window) })
	receiveItem := menu.Add("")
	receiveItem.OnClick(func(*application.Context) {
		go tray().ReceiveAll(ctx)
	})
	menu.AddSeparator()
	quitItem := menu.Add("")
	quitItem.OnClick(func(*application.Context) { quit() })
	stopItem := menu.Add("")
	stopItem.OnClick(func(*application.Context) {
		go func() {
			// A stopped agent is not an obstacle to leaving.
			if err := tray().ShutdownAgent(ctx); err != nil {
				log.Warn("cannot stop the agent", "error", err)
			}
			quit()
		}()
	})
	icon.SetIcon(icons[services.TrayNormal])
	icon.SetMenu(menu)
	icon.OnClick(func() { showWindow(window) })
	icon.OnRightClick(icon.ShowMenu)

	// The state comes from the tray, the language from the settings.
	var mu sync.Mutex
	state, language := services.TrayNormal, "ru"
	setState := func(next services.TrayState) {
		mu.Lock()
		defer mu.Unlock()
		state = next
		icon.SetIcon(icons[state])
		icon.SetTooltip(texts[language].tooltips[state])
	}
	setLanguage := func(next string) {
		mu.Lock()
		defer mu.Unlock()
		language = next
		t := texts[language]
		openItem.SetLabel(t.open)
		receiveItem.SetLabel(t.receive)
		quitItem.SetLabel(t.quit)
		stopItem.SetLabel(t.stop)
		icon.SetTooltip(t.tooltips[state])
	}
	setLanguage(language)
	return setState, setLanguage, nil
}
