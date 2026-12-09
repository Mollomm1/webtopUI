package agent

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"
)

// Main runs webtopui-agent with the environment's configuration and
// returns the process exit code.
func Main(version string, args []string) int {
	for _, a := range args {
		if a == "-version" || a == "--version" {
			fmt.Println("webtopui-agent", version)
			return 0
		}
		if a == "-healthcheck" || a == "--healthcheck" {
			return Healthcheck()
		}
	}
	level := slog.LevelInfo
	switch strings.ToLower(os.Getenv("WEBTOPUI_AGENT_LOG_LEVEL")) {
	case "debug":
		level = slog.LevelDebug
	case "warn":
		level = slog.LevelWarn
	case "error":
		level = slog.LevelError
	}
	log := slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: level}))
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	cfg := ConfigFromEnv(version)
	var a *Agent
	backoff := 2 * time.Second
	for {
		var err error
		a, err = New(ctx, cfg, log)
		if err == nil {
			break
		}
		log.Error("agent start failed; retrying", "err", err, "in", backoff)
		select {
		case <-ctx.Done():
			return 1
		case <-time.After(backoff):
		}
		backoff = min(backoff*2, time.Minute)
	}
	log.Info("webtopui-agent running", "host", a.HostID(), "version", version, "self", a.self)
	if err := a.Run(ctx); err != nil {
		log.Error("agent stopped", "err", err)
		return 1
	}
	return 0
}

// healthFile, in the state directory, is rewritten after every successful
// heartbeat.
const (
	healthFile   = "healthy"
	healthMaxAge = 2 * time.Minute
)

// Healthcheck returns 0 when the agent's last successful heartbeat is
// recent. The image's HEALTHCHECK runs it in agent containers (the
// manager's own check probes its HTTP port, which agents do not serve).
func Healthcheck() int {
	fi, err := os.Stat(filepath.Join(ConfigFromEnv("").StateDir, healthFile))
	if err != nil {
		fmt.Fprintln(os.Stderr, "webtopui-agent: no successful heartbeat yet")
		return 1
	}
	if age := time.Since(fi.ModTime()); age > healthMaxAge {
		fmt.Fprintf(os.Stderr, "webtopui-agent: last successful heartbeat %s ago\n", age.Round(time.Second))
		return 1
	}
	return 0
}
