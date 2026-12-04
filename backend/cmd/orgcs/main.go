// Command orgcs runs one or more backend services.
//
//	orgcs all                      # every service in one process (development)
//	orgcs fleet telemetry          # a subset
//	orgcs control                  # one service per container (deployment)
//	orgcs version
//	orgcs hash-password < pw.txt   # bcrypt for NATS auth.conf (scripts/enroll-robot.sh)
//
// Configuration is read from ORGCS_* environment variables (see .env.example).
package main

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"slices"
	"strings"
	"syscall"
	"time"

	"golang.org/x/crypto/bcrypt"

	"github.com/ansl/ground-control/backend/internal/app"
	"github.com/ansl/ground-control/backend/internal/platform/config"
	"github.com/ansl/ground-control/backend/internal/platform/logging"
	"github.com/ansl/ground-control/backend/internal/platform/tracing"
	"github.com/ansl/ground-control/backend/internal/services/audit"
	"github.com/ansl/ground-control/backend/internal/services/control"
	"github.com/ansl/ground-control/backend/internal/services/fleet"
	"github.com/ansl/ground-control/backend/internal/services/media"
	"github.com/ansl/ground-control/backend/internal/services/mission"
	"github.com/ansl/ground-control/backend/internal/services/team"
	"github.com/ansl/ground-control/backend/internal/services/telemetry"
	"github.com/ansl/ground-control/backend/internal/services/users"
)

// version is set at build time: -ldflags "-X main.version=..."
var version = "dev"

// modules in start order. Fleet first: it publishes the registry others read.
var modules = []app.Module{fleet.Module, users.Module, telemetry.Module, mission.Module, control.Module, media.Module, audit.Module, team.Module}

func usage() {
	names := make([]string, 0, len(modules))
	for _, m := range modules {
		names = append(names, m.Name)
	}
	fmt.Fprintf(os.Stderr, "usage: orgcs <all | version | %s ...>\n", strings.Join(names, " | "))
}

func main() {
	if len(os.Args) < 2 {
		usage()
		os.Exit(2)
	}
	switch os.Args[1] {
	case "version":
		fmt.Println(version)
		return
	case "hash-password":
		if err := hashPassword(); err != nil {
			fmt.Fprintln(os.Stderr, "hash-password:", err)
			os.Exit(1)
		}
		return
	}
	selected, err := selectModules(os.Args[1:])
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		usage()
		os.Exit(2)
	}
	if err := run(selected); err != nil {
		fmt.Fprintln(os.Stderr, "fatal:", err)
		os.Exit(1)
	}
}

func selectModules(args []string) ([]app.Module, error) {
	if len(args) == 1 && args[0] == "all" {
		return modules, nil
	}
	var out []app.Module
	for _, m := range modules {
		if slices.Contains(args, m.Name) {
			out = append(out, m)
		}
	}
	for _, a := range args {
		if !slices.ContainsFunc(modules, func(m app.Module) bool { return m.Name == a }) {
			return nil, fmt.Errorf("unknown service %q", a)
		}
	}
	if len(out) == 0 {
		return nil, errors.New("no service selected")
	}
	return out, nil
}

func run(selected []app.Module) error {
	cfg, err := config.Load()
	if err != nil {
		return fmt.Errorf("config: %w", err)
	}
	names := make([]string, 0, len(selected))
	for _, m := range selected {
		names = append(names, m.Name)
	}
	name := "orgcs-" + strings.Join(names, "+")
	log := slog.New(tracing.LogHandler{Handler: logging.New(cfg.LogLevel, cfg.LogJSON, name).Handler()})
	log.Info("starting", "version", version, "services", names, "env", cfg.Env, "auth", cfg.Auth.Mode)

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	shutdownTracing, err := tracing.Setup(ctx, log, name, version)
	if err != nil {
		return fmt.Errorf("tracing: %w", err)
	}
	defer func() {
		sctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = shutdownTracing(sctx)
	}()

	deps, err := app.Build(ctx, cfg, log, name)
	if err != nil {
		return err
	}
	defer deps.Close()
	for _, m := range selected {
		if err := m.Register(ctx, deps); err != nil {
			return fmt.Errorf("start %s: %w", m.Name, err)
		}
		log.Info("service registered", "service", m.Name)
	}
	return deps.Server.Run(ctx)
}

// hashPassword reads one password line from stdin (never argv: it would
// show in `ps`) and prints its bcrypt hash, the format NATS accepts in
// auth.conf. Cost 11 keeps a robot reconnect storm cheap for the server.
func hashPassword() error {
	line, err := bufio.NewReader(os.Stdin).ReadString('\n')
	if err != nil && line == "" {
		return errors.New("no password on stdin")
	}
	pw := strings.TrimRight(line, "\r\n")
	if len(pw) < 16 {
		return errors.New("password shorter than 16 characters")
	}
	h, err := bcrypt.GenerateFromPassword([]byte(pw), 11)
	if err != nil {
		return err
	}
	fmt.Println(string(h))
	return nil
}
