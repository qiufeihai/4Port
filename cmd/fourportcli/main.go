package main

import (
	"context"
	"flag"
	"fmt"
	"log"
	"os"
	"os/signal"
	"syscall"

	"fourport/internal/client"
	"fourport/internal/clientgui"
)

func main() {
	log.SetFlags(log.LstdFlags | log.Lmicroseconds)

	mode := "gui"
	if len(os.Args) > 1 {
		switch os.Args[1] {
		case "connect", "gui":
			mode = os.Args[1]
		}
	}

	switch mode {
	case "connect":
		connect(os.Args[2:])
	default:
		guiArgs := os.Args[1:]
		if len(os.Args) > 1 && os.Args[1] == "gui" {
			guiArgs = os.Args[2:]
		}
		gui(guiArgs)
	}
}

func usage() {
	fmt.Fprintf(os.Stderr, "Usage:\n")
	fmt.Fprintf(os.Stderr, "  fourportcli gui --listen 127.0.0.1:18091 --config configs/client.gui.json\n")
	fmt.Fprintf(os.Stderr, "  fourportcli connect --relay 127.0.0.1:9000 --token <token> --local-port 15432\n")
}

func connect(args []string) {
	fs := flag.NewFlagSet("connect", flag.ExitOnError)
	relayAddr := fs.String("relay", "", "relay address")
	token := fs.String("token", "", "client access token")
	localHost := fs.String("local-host", "127.0.0.1", "local bind host")
	localPort := fs.Int("local-port", 15432, "local bind port")
	heartbeat := fs.Int("heartbeat-seconds", 15, "heartbeat interval in seconds")
	fs.Parse(args)

	if *relayAddr == "" || *token == "" {
		log.Fatal("relay and token are required")
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	cfg := client.Config{
		RelayAddr:        *relayAddr,
		Token:            *token,
		LocalHost:        *localHost,
		LocalPort:        *localPort,
		HeartbeatSeconds: *heartbeat,
	}

	if err := client.Run(ctx, cfg); err != nil {
		log.Fatal(err)
	}
}

func gui(args []string) {
	fs := flag.NewFlagSet("fourportcli gui", flag.ExitOnError)
	configPath := fs.String("config", "configs/client.gui.json", "gui client config path")
	listenAddr := fs.String("listen", "127.0.0.1:18091", "local gui listen address")
	openBrowser := fs.Bool("open-browser", true, "open local gui in browser")
	fs.Parse(args)

	server, err := clientgui.NewServer(clientgui.Config{
		ListenAddr:  *listenAddr,
		ConfigPath:  *configPath,
		OpenBrowser: *openBrowser,
	})
	if err != nil {
		log.Fatal(err)
	}

	log.Printf("client gui listening on http://%s", *listenAddr)
	if err := server.ListenAndServe(); err != nil {
		log.Fatal(err)
	}
}
