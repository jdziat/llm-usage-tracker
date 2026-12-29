package main

import (
	"embed"
	"log"
	"net/http"

	"github.com/wailsapp/wails/v3/pkg/application"
	"github.com/wailsapp/wails/v3/pkg/events"
)

//go:embed all:frontend/dist
var embeddedFS embed.FS

const desktopCSP = "default-src 'self'; script-src 'self'; style-src 'self' 'unsafe-inline'; img-src 'self' data:; font-src 'self' data:; connect-src 'self' wails: http://wails.localhost:* ws://wails.localhost:*; object-src 'none'; base-uri 'none'; form-action 'none'; frame-ancestors 'none'"

func withSecurityHeaders(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("X-Frame-Options", "DENY")
		h.Set("Referrer-Policy", "no-referrer")
		h.Set("Content-Security-Policy", desktopCSP)
		if next != nil {
			next.ServeHTTP(w, r)
		}
	})
}

func main() {
	app := application.New(application.Options{
		Name: "llmut",
		Services: []application.Service{
			application.NewService(NewUsageService()),
		},
		Assets: application.AssetOptions{
			Handler:    application.BundledAssetFileServer(embeddedFS),
			Middleware: withSecurityHeaders,
		},
	})

	app.Window.NewWithOptions(application.WebviewWindowOptions{
		Title:  "llmut",
		Width:  1100,
		Height: 720,
		URL:    "/",
	})

	app.Event.OnApplicationEvent(events.Common.ApplicationStarted, func(*application.ApplicationEvent) {
		startUsageWatch(app)
	})

	if err := app.Run(); err != nil {
		log.Fatal(err)
	}
}
