package main

import (
	"flag"
	"fmt"
	"log"
	"os"
	"os/signal"
	"syscall"
	"time"

	"fourport/internal/auth"
	"fourport/internal/control"
	"fourport/internal/relay"
)

func main() {
	log.SetFlags(log.LstdFlags | log.Lmicroseconds)

	if len(os.Args) < 2 {
		usage()
		os.Exit(1)
	}

	switch os.Args[1] {
	case "serve":
		serve(os.Args[2:])
	case "token":
		token(os.Args[2:])
	default:
		usage()
		os.Exit(1)
	}
}

func usage() {
	fmt.Fprintf(os.Stderr, "Usage:\n")
	fmt.Fprintf(os.Stderr, "  relayd serve --listen :9000 --http-listen :8080 --agent-secret secret --token-secret secret\n")
	fmt.Fprintf(os.Stderr, "  relayd token --token-secret secret --service-id db --ttl 1h --max-connections 1\n")
}

func serve(args []string) {
	fs := flag.NewFlagSet("serve", flag.ExitOnError)
	listen := fs.String("listen", ":9000", "relay listen address")
	httpListen := fs.String("http-listen", ":8080", "control plane http listen address")
	relayPublicAddr := fs.String("relay-public-addr", "", "public relay address shown to web console and bind api")
	agentSecret := fs.String("agent-secret", "", "shared secret used by agents")
	tokenSecret := fs.String("token-secret", "", "secret used to sign client tokens")
	idleTimeout := fs.Duration("idle-timeout", 45*time.Second, "idle connection timeout")
	fs.Parse(args)

	if *agentSecret == "" || *tokenSecret == "" {
		log.Fatal("agent-secret and token-secret are required")
	}

	srv := relay.NewServer(relay.ServerConfig{
		ListenAddr:  *listen,
		AgentSecret: *agentSecret,
		TokenSecret: *tokenSecret,
		IdleTimeout: *idleTimeout,
	})

	relayAddrForUI := *relayPublicAddr
	if relayAddrForUI == "" {
		relayAddrForUI = *listen
	}

	ctrl, err := control.NewServer(control.Config{
		ListenAddr:  *httpListen,
		RelayAddr:   relayAddrForUI,
		AgentSecret: *agentSecret,
		TokenSecret: *tokenSecret,
		Relay:       srv,
	})
	if err != nil {
		log.Fatal(err)
	}

	errCh := make(chan error, 2)
	go func() {
		log.Printf("control plane listening on %s", *httpListen)
		errCh <- ctrl.ListenAndServe()
	}()
	go func() {
		log.Printf("relay listening on %s", *listen)
		errCh <- srv.ListenAndServe()
	}()

	sigCh := make(chan os.Signal, 1)
	signal.Notify(sigCh, os.Interrupt, syscall.SIGTERM)

	select {
	case err := <-errCh:
		log.Fatal(err)
	case sig := <-sigCh:
		log.Printf("received signal %s, shutting down", sig)
	}
}

func token(args []string) {
	fs := flag.NewFlagSet("token", flag.ExitOnError)
	tokenSecret := fs.String("token-secret", "", "secret used to sign client tokens")
	serviceID := fs.String("service-id", "", "target service id")
	subject := fs.String("subject", "guest", "token subject")
	note := fs.String("note", "", "optional note")
	ttl := fs.Duration("ttl", time.Hour, "token ttl")
	maxConnections := fs.Int("max-connections", 1, "maximum concurrent streams per client connection")
	fs.Parse(args)

	if *tokenSecret == "" || *serviceID == "" {
		log.Fatal("token-secret and service-id are required")
	}

	token, err := auth.Sign(auth.TokenClaims{
		ServiceID:      *serviceID,
		Subject:        *subject,
		ExpireAt:       time.Now().Add(*ttl).Unix(),
		MaxConnections: *maxConnections,
		Note:           *note,
	}, *tokenSecret)
	if err != nil {
		log.Fatal(err)
	}

	fmt.Println(token)
}
