package main

import (
	"context"
	_ "embed"
	"fmt"
	"log/slog"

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

// The texts of the native menu and tooltips are Russian until the choice of the
// language (T4.11).
var trayTooltips = map[services.TrayState]string{ //nolint:gochecknoglobals // a constant table
	services.TrayNormal:   brand.ProductName,
	services.TrayIncoming: brand.ProductName + " — есть входящие изменения",
	services.TrayError:    brand.ProductName + " — нет связи с сервером",
	services.TraySyncing:  brand.ProductName + " — идёт синхронизация",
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
// the function that shows a state on it.
func addTray(ctx context.Context, app *application.App, window *application.WebviewWindow,
	tray func() *services.Tray, quit func(), log *slog.Logger,
) (func(services.TrayState), error) {
	icons, err := services.TrayIcons(appIcon)
	if err != nil {
		return nil, fmt.Errorf("make the icons of the tray: %w", err)
	}
	icon := app.SystemTray.New()
	menu := app.NewMenu()
	menu.Add("Открыть " + brand.ProductName).OnClick(func(*application.Context) { showWindow(window) })
	menu.Add("Получить последнее во всех рабочих копиях").OnClick(func(*application.Context) {
		go tray().ReceiveAll(ctx)
	})
	menu.AddSeparator()
	menu.Add("Выход").OnClick(func(*application.Context) { quit() })
	menu.Add("Остановить агент и выйти").OnClick(func(*application.Context) {
		go func() {
			// A stopped agent is not an obstacle to leaving.
			if err := tray().ShutdownAgent(ctx); err != nil {
				log.Warn("cannot stop the agent", "error", err)
			}
			quit()
		}()
	})
	icon.SetIcon(icons[services.TrayNormal])
	icon.SetTooltip(trayTooltips[services.TrayNormal])
	icon.SetMenu(menu)
	icon.OnClick(func() { showWindow(window) })
	icon.OnRightClick(icon.ShowMenu)
	return func(state services.TrayState) {
		icon.SetIcon(icons[state])
		icon.SetTooltip(trayTooltips[state])
	}, nil
}
