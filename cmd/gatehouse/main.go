// Command gatehouse is an HTTP reverse proxy and traffic gateway.
package main

import (
	"context"
	"flag"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"syscall"

	"github.com/siddharthadhyani/gatehouse/internal/config"
	"github.com/siddharthadhyani/gatehouse/internal/logging"
	"github.com/siddharthadhyani/gatehouse/internal/server"
)

// version is injected by the build: -ldflags "-X main.version=$(git describe)".
var version = "dev"

func main() {
	if err := run(); err != nil {
		fmt.Fprintf(os.Stderr, "gatehouse: %v\n", err)
		os.Exit(1)
	}
}

func run() error {
	fs := flag.NewFlagSet("gatehouse", flag.ContinueOnError)
	configPath := fs.String("config", "config/gatehouse.json", "path to the JSON configuration file")
	printVersion := fs.Bool("version", false, "print the version and exit")
	if err := fs.Parse(os.Args[1:]); err != nil {
		return err
	}
	if *printVersion {
		fmt.Println(version)
		return nil
	}

	// Load before building the logger: an invalid config should fail with a
	// clear message, not after a half-initialised process starts logging.
	cfg, err := config.Load(*configPath)
	if err != nil {
		return err
	}

	logger := logging.New(os.Stdout, cfg.Log.Format, cfg.Log.Level)
	logger.Info("starting gatehouse", slog.String("version", version), slog.String("config", *configPath))

	srv, err := server.New(server.Options{
		Config:     cfg,
		ConfigPath: *configPath,
		Logger:     logger,
		Version:    version,
	})
	if err != nil {
		return err
	}

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	// SIGHUP is deliberately separate from the shutdown signals: reload must
	// not be able to terminate the process.
	hup := make(chan os.Signal, 1)
	signal.Notify(hup, syscall.SIGHUP)
	defer signal.Stop(hup)

	go func() {
		for {
			select {
			case <-ctx.Done():
				return
			case <-hup:
				logger.Info("SIGHUP received, reloading configuration")
				if err := srv.Reload(); err != nil {
					logger.Error("reload failed, keeping the previous configuration", slog.String("error", err.Error()))
				}
			}
		}
	}()

	if err := srv.Run(ctx); err != nil {
		return fmt.Errorf("run: %w", err)
	}
	return nil
}
