package main

import (
	"embed"
	"flag"
	"io/fs"
	"log"

	"github.com/wailsapp/wails/v3/pkg/application"
	"github.com/wailsapp/wails/v3/pkg/events"
)

//go:embed all:frontend
var frontendFS embed.FS

func main() {
	openSession := flag.String("open", "", "open this session's console at startup")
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
		// Closing the list window is the exit gesture; terminal windows must
		// not keep an invisible shell alive.
		Windows: application.WindowsOptions{
			DisableQuitOnLastWindowClosed: true,
		},
	})

	list := app.Window.NewWithOptions(application.WebviewWindowOptions{
		Name:             "main",
		Title:            "ttypal desktop",
		Width:            980,
		Height:           700,
		MinWidth:         780,
		MinHeight:        520,
		URL:              "/",
		BackgroundColour: application.NewRGB(11, 15, 20),
	})
	list.OnWindowEvent(events.Common.WindowClosing, manager.onListClosing)
	manager.attach(app, list)

	if *openSession != "" {
		if err := manager.openConsole(*openSession); err != nil {
			log.Printf("open %s: %v", *openSession, err)
		}
	}

	if err := app.Run(); err != nil {
		log.Fatal(err)
	}
}
