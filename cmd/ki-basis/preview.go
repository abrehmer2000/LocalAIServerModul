package main

import (
	"context"
	"errors"
	"flag"
	"localaiserver/internal/central"
	"localaiserver/internal/config"
	"net"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"
)

func previewCommand(args []string) error {
	flags := flag.NewFlagSet("web-preview", flag.ContinueOnError)
	listen := flags.String("listen", "0.0.0.0:3000", "development preview listener")
	backend := flags.String("backend", "https://127.0.0.1:8443", "local gateway origin")
	management := flags.Bool("management", false, "enable dashboard management and API test forwarding (loopback only)")
	ca := flags.String("ca", "", "gateway CA certificate")
	if err := flags.Parse(args); err != nil {
		return err
	}
	if *management {
		host, _, err := net.SplitHostPort(*listen)
		if err != nil || !config.IsLoopback(host) {
			return errors.New("management browser listener must be loopback")
		}
	}
	handler, err := central.BrowserHandler(*backend, *ca, *management)
	if err != nil {
		return err
	}
	server := &http.Server{
		Addr:              *listen,
		Handler:           handler,
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       15 * time.Second,
		WriteTimeout:      20 * time.Second,
		IdleTimeout:       30 * time.Second,
		MaxHeaderBytes:    16 << 10,
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	result := make(chan error, 1)
	go func() { result <- server.ListenAndServe() }()
	select {
	case err := <-result:
		if errors.Is(err, http.ErrServerClosed) {
			return nil
		}
		return err
	case <-ctx.Done():
		shutdown, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		return server.Shutdown(shutdown)
	}
}
