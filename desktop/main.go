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

	report := ensureTools()
	for _, file := range report.Files {
		log.Printf("installed core: %s", file)
	}
	for _, link := range report.Links {
		log.Printf("on PATH: %s", link)
	}
	for _, note := range report.Notes {
		log.Printf("setup note: %s", note)
	}
	for _, warning := range report.Warnings {
		log.Printf("setup: %s", warning)
	}

	core, coreErr := findCore()
	var skillPath string
	var skillWarnings []string
	if coreErr != nil {
		log.Printf("ttypal core: %v", coreErr)
	} else {
		log.Printf("ttypal core: %s (%s)", core.Version, core.Path)
		skillPath, skillWarnings = installSkillSync(core)
		if skillPath != "" {
			log.Printf("AI skill: %s", skillPath)
		}
		for _, warning := range skillWarnings {
			log.Printf("AI skill: %s", warning)
		}
	}
	manager := NewManager(core, coreErr)
	manager.setSetup(setupNotice(report, skillWarnings))

	app := application.New(application.Options{
		Name:        "ttypal desktop",
		Description: "Serial console desktop shell for ttypal",
		Services: []application.Service{
			application.NewService(&SessionService{mgr: manager}),
			application.NewService(&SettingsService{}),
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
	// A hook, not a listener: Wails v3 runs listeners concurrently, so a
	// listener may cancel after the built-in close handler has already
	// destroyed the window. Hooks run synchronously and can veto the close.
	win.RegisterHook(events.Common.WindowClosing, manager.onMainClosing)
	manager.attach(app, win)

	if err := app.Run(); err != nil {
		log.Fatal(err)
	}
}
