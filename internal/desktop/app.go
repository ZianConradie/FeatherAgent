package desktop

import (
	"embed"
	"fmt"
	"github.com/wailsapp/wails/v3/pkg/application"
	"net/http"
)

//go:embed web/*
var web embed.FS

//go:embed featheragent.png
var appIcon []byte

func Run() error {
	backend, e := NewBackend()
	if e != nil {
		return fmt.Errorf("connect to FeatherAgent gateway: %w", e)
	}
	defer backend.Close()
	handler := application.BundledAssetFileServer(web)
	app := application.New(application.Options{Name: "FeatherAgent", Description: "FeatherAgent coding assistant", Icon: appIcon, Services: []application.Service{application.NewService(backend)}, Assets: application.AssetOptions{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { handler.ServeHTTP(w, r) })}, Mac: application.MacOptions{ApplicationShouldTerminateAfterLastWindowClosed: true}})
	backend.setApp(app)
	app.Window.NewWithOptions(mainWindowOptions())
	if e = app.Run(); e != nil {
		return fmt.Errorf("run FeatherAgent desktop window: %w", e)
	}
	return nil
}

func mainWindowOptions() application.WebviewWindowOptions {
	return application.WebviewWindowOptions{Title: "FeatherAgent", Name: "main", Width: 1440, Height: 920, MinWidth: 700, MinHeight: 480, URL: "/", BackgroundColour: application.NewRGB(10, 15, 24)}
}
