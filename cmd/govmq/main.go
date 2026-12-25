package main

import (
	"context"
	"errors"
	"fmt"
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"
	_ "time/tzdata"

	assets "govmq"
	"govmq/internal/govmq"
)

func main() {
	if err := run(); err != nil {
		message := govmq.DiagnosticMessage(err)
		var ce commandError
		if errors.As(err, &ce) {
			message = ce.Error()
		}
		log.Printf("[govmq] %s", message)
		os.Exit(1)
	}
}
func run() error {
	options, err := parseCommand(os.Args[1:])
	if err != nil {
		return err
	}
	if options.Help {
		fmt.Println(commandUsage)
		return nil
	}
	command := options.Name
	if command == "healthcheck" {
		return healthcheck()
	}
	cfg, err := govmq.LoadConfig(".env")
	if err != nil {
		return err
	}
	if command == "serve" || command == "run" {
		cfg.Listen, err = options.listenAddress(cfg.Listen)
		if err != nil {
			return err
		}
	}
	store, err := govmq.NewStore(cfg, assets.Assets)
	if err != nil {
		return err
	}
	defer store.Pool.Close()
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	switch command {
	case "init", "app:init":
		if err = store.Initialize(ctx); err != nil {
			return err
		}
		fmt.Println("数据库与管理员初始化完成，版本", govmq.SchemaVersion)
		return nil
	case "notify:work", "worker":
		if err = store.Bootstrap(ctx, true); err != nil {
			return err
		}
		return worker(ctx, govmq.NewWorker(store), options.Once)
	case "serve", "run":
		app, err := govmq.NewApp(store, assets.Assets)
		if err != nil {
			return err
		}
		if err = store.Bootstrap(ctx, true); err != nil {
			govmq.LogDiagnostic("bootstrap_unavailable", err)
		}
		workerDone := make(chan struct{})
		go func() { defer close(workerDone); _ = worker(ctx, app, false) }()
		server := &http.Server{Addr: cfg.Listen, Handler: app, ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 15 * time.Second, WriteTimeout: 45 * time.Second, IdleTimeout: 60 * time.Second, MaxHeaderBytes: 1 << 20}
		serverDone := make(chan struct{})
		go func() {
			defer close(serverDone)
			<-ctx.Done()
			shutdown, cancel := context.WithTimeout(context.Background(), 15*time.Second)
			defer cancel()
			_ = server.Shutdown(shutdown)
		}()
		log.Printf("[govmq] listening on %s", cfg.Listen)
		err = server.ListenAndServe()
		stop()
		<-workerDone
		<-serverDone
		if errors.Is(err, http.ErrServerClosed) {
			return nil
		}
		return err
	default:
		return commandError(commandUsage)
	}
}

func healthcheck() error {
	address := os.Getenv("HEALTHCHECK_ADDR")
	if address == "" {
		cfg, err := govmq.LoadConfig(".env")
		if err != nil {
			return err
		}
		address, err = healthcheckAddress(cfg.Listen)
		if err != nil {
			return err
		}
	}
	client := &http.Client{Timeout: 3 * time.Second}
	res, err := client.Get("http://" + address + "/healthz")
	if err != nil {
		return err
	}
	defer res.Body.Close()
	if res.StatusCode != 200 {
		return fmt.Errorf("healthcheck_failed")
	}
	return nil
}

func healthcheckAddress(listen string) (string, error) {
	host, port, err := net.SplitHostPort(listen)
	if err != nil {
		return "", fmt.Errorf("healthcheck_listen_address_invalid")
	}
	switch host {
	case "", "0.0.0.0":
		host = "127.0.0.1"
	case "::":
		host = "::1"
	}
	return net.JoinHostPort(host, port), nil
}
func worker(ctx context.Context, a *govmq.App, once bool) error {
	for {
		err := a.Store.Bootstrap(ctx, false)
		if err == nil {
			_, err = a.RunDue(ctx, 20, nil)
		}
		if err == nil {
			_, err = a.Cleanup(ctx)
		}
		if err != nil && ctx.Err() == nil {
			govmq.LogDiagnostic("notification_worker_failed", err)
		}
		if once {
			return err
		}
		if ctx.Err() != nil {
			return nil
		}
		timer := time.NewTimer(2 * time.Second)
		select {
		case <-ctx.Done():
			timer.Stop()
			return nil
		case <-timer.C:
		}
	}
}
