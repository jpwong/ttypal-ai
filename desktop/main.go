package main

import (
	"embed"
	"flag"
	"io/fs"
	"log"
	"net/url"

	"github.com/wailsapp/wails/v3/pkg/application"
	"github.com/wailsapp/wails/v3/pkg/events"
)

//go:embed all:frontend
var frontendFS embed.FS

func main() {
	openSession := flag.String("open", "", "open this session's console tab at startup")
	flag.Parse()

	frontend, err := fs.Sub(frontendFS, "frontend")
	if err != nil {
		log.Fatal(err)
	}

	core, coreErr := findCore()
	if coreErr != nil {
		log.Printf("ttypal core: %v", coreErr)
	} else {
		log.Printf("ttypal core: %s (%s)", core.Version, core.Path)
	}
	manager := NewManager(core, coreErr)

	app := application.New(application.Options{
		Name:        "ttypal desktop",
		Description: "Serial console desktop shell for ttypal",
		Services: []application.Service{
			application.NewService(&SessionService{mgr: manager}),
		},
		Assets: application.AssetOptions{
			Handler: application.BundledAssetFileServer(frontend),
		},
		// Closing the main window is the exit gesture; session tabs must not
		// keep an invisible shell alive.
		Windows: application.WindowsOptions{
			DisableQuitOnLastWindowClosed: true,
		},
	})

	startURL := "/"
	if *openSession != "" {
		startURL = "/?open=" + url.QueryEscape(*openSession)
	}

	win := app.Window.NewWithOptions(application.WebviewWindowOptions{
		Name:             "main",
		Title:            "ttypal desktop",
		Width:            1180,
		Height:           760,
		MinWidth:         820,
		MinHeight:        520,
		URL:              startURL,
		BackgroundColour: application.NewRGB(11, 15, 20),
	})
	win.OnWindowEvent(events.Common.WindowClosing, manager.onMainClosing)
	manager.attach(app, win)

	if err := app.Run(); err != nil {
		log.Fatal(err)
	}
}
