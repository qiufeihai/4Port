package main

import (
	"context"
	"flag"
	"log"
	"os"
	"os/signal"
	"syscall"

	"fourport/internal/agent"
	"fourport/internal/agentgui"
)

func main() {
	log.SetFlags(log.LstdFlags | log.Lmicroseconds)

	mode := "gui"
	if len(os.Args) > 1 {
		switch os.Args[1] {
		case "run", "gui":
			mode = os.Args[1]
		}
	}

	switch mode {
	case "run":
		run(os.Args[2:])
	default:
		guiArgs := os.Args[1:]
		if len(os.Args) > 1 && os.Args[1] == "gui" {
			guiArgs = os.Args[2:]
		}
		gui(guiArgs)
	}
}

func run(args []string) {
	fs := flag.NewFlagSet("agentd run", flag.ExitOnError)
	configPath := fs.String("config", "configs/agent.example.json", "agent config path")
	fs.Parse(args)

	cfg, err := agent.LoadConfig(*configPath)
	if err != nil {
		log.Fatal(err)
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	if err := agent.Run(ctx, cfg); err != nil {
		log.Fatal(err)
	}
}

func gui(args []string) {
	fs := flag.NewFlagSet("agentd gui", flag.ExitOnError)
	configPath := fs.String("config", "configs/agent.gui.json", "gui agent config path")
	listenAddr := fs.String("listen", "127.0.0.1:18090", "local gui listen address")
	openBrowser := fs.Bool("open-browser", true, "open local gui in browser")
	fs.Parse(args)

	server, err := agentgui.NewServer(agentgui.Config{
		ListenAddr:  *listenAddr,
		ConfigPath:  *configPath,
		OpenBrowser: *openBrowser,
	})
	if err != nil {
		log.Fatal(err)
	}

	log.Printf("agent gui listening on http://%s", *listenAddr)
	if err := server.ListenAndServe(); err != nil {
		log.Fatal(err)
	}
}
