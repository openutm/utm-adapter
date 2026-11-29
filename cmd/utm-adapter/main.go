package main

import (
	"context"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/openutm/utm-adapter/internal/adapter"
)

const (
	exitConfig  = 2
	exitStartup = 3
	exitMAVLink = 4
	exitUTM     = 8
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	code := run(ctx, os.Args[1:], os.Stderr)
	stop()
	os.Exit(code)
}

func run(ctx context.Context, args []string, output io.Writer) int {
	flags := flag.NewFlagSet("utm-adapter", flag.ContinueOnError)
	flags.SetOutput(output)
	config := flags.String("config", adapter.ConfigPath(), "product.json configuration path")
	check := flags.Bool("check", false, "probe MAVLink and Flight Blender read access, then exit")
	timeout := flags.Duration("timeout", 20*time.Second, "maximum time for the initial connection check")
	interval := flags.Duration("status-interval", 15*time.Second, "maximum interval between runtime status logs")
	logLevel := flags.String("log-level", "info", "log level (debug, info, warn, error)")
	logFormat := flags.String("log-format", "text", "log format (text, json)")
	if err := flags.Parse(args); err != nil {
		if err == flag.ErrHelp {
			return 0
		}
		return exitConfig
	}
	var level slog.Level
	if flags.NArg() != 0 || *timeout <= 0 || *interval <= 0 || level.UnmarshalText([]byte(*logLevel)) != nil {
		fmt.Fprintln(output, "invalid arguments; see utm-adapter --help")
		return exitConfig
	}
	options := &slog.HandlerOptions{Level: level}
	var handler slog.Handler
	switch *logFormat {
	case "text":
		handler = slog.NewTextHandler(output, options)
	case "json":
		handler = slog.NewJSONHandler(output, options)
	default:
		fmt.Fprintln(output, "invalid log format; use text or json")
		return exitConfig
	}
	log := slog.New(handler)
	explicitConfig := os.Getenv("UTM_ADAPTER_CONFIG") != ""
	flags.Visit(func(f *flag.Flag) {
		explicitConfig = explicitConfig || f.Name == "config"
	})
	if explicitConfig {
		if _, err := os.Stat(*config); err != nil {
			log.Error("configuration file unavailable", "error", err)
			return exitConfig
		}
	}
	service, err := adapter.NewHeadlessService(*config, *check)
	if err != nil {
		log.Error("configuration or local storage error", "error", err)
		return exitConfig
	}
	defer service.Close()
	if err := service.Start(); err != nil {
		log.Error("connection startup failed", "error", err)
		return exitStartup
	}

	log.Info("adapter connection check started", "preflight", *check, "timeout", *timeout)
	startup, cancel := context.WithTimeout(ctx, *timeout)
	status := initialStatus(startup, service)
	cancel()
	if ctx.Err() != nil {
		return 0
	}
	code := statusCode(status)
	logStatus(log, status, *check && code != 0)
	if *check {
		return code
	}
	ticker := time.NewTicker(250 * time.Millisecond)
	defer ticker.Stop()
	last := status
	lastLogged := time.Now()
	for {
		select {
		case <-ctx.Done():
			log.Info("adapter stopping")
			return 0
		case <-ticker.C:
			status := service.ConnectionStatus()
			if changed(last, status) || time.Since(lastLogged) >= *interval {
				logStatus(log, status, false)
				lastLogged = time.Now()
				last = status
			}
		}
	}
}

func initialStatus(ctx context.Context, service *adapter.Service) adapter.ConnectionStatus {
	ticker := time.NewTicker(250 * time.Millisecond)
	defer ticker.Stop()
	for {
		status := service.ConnectionStatus()
		utmChecked := status.FlightBlender.State == "error" || status.Access.State == "error" || status.Access.State == "connected"
		if status.MAVLink.State == "connected" && utmChecked {
			return status
		}
		select {
		case <-ctx.Done():
			return service.ConnectionStatus()
		case <-ticker.C:
		}
	}
}

func changed(a, b adapter.ConnectionStatus) bool {
	return a.MAVLink.State != b.MAVLink.State ||
		a.FlightBlender.State != b.FlightBlender.State ||
		a.Access.State != b.Access.State ||
		a.Delivery.State != b.Delivery.State ||
		a.Delivery.Detail != b.Delivery.Detail
}

func statusCode(status adapter.ConnectionStatus) int {
	code := 0
	if status.MAVLink.State != "connected" {
		code |= exitMAVLink
	}
	if status.FlightBlender.State != "connected" || status.Access.State != "connected" {
		code |= exitUTM
	}
	return code
}

func logStatus(log *slog.Logger, status adapter.ConnectionStatus, failedCheck bool) {
	level := slog.LevelInfo
	if failedCheck {
		level = slog.LevelError
	} else if statusCode(status) != 0 || status.Delivery.State == "error" {
		level = slog.LevelWarn
	}
	log.Log(context.Background(), level, "connection status",
		"mavlink", status.MAVLink.State, "mavlink_detail", status.MAVLink.Detail,
		"utm", status.FlightBlender.State, "utm_detail", status.FlightBlender.Detail,
		"access", status.Access.State, "access_detail", status.Access.Detail,
		"delivery", status.Delivery.State, "delivery_detail", status.Delivery.Detail,
		"frames", status.Frames, "parse_errors", status.ParseErrors, "sent", status.Sent)
	log.Debug("MAVLink parser", "last_parse_error", status.LastParseError)
}
