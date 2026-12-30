package main

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/FMDigitech/opsgate/internal/ai"
	"github.com/FMDigitech/opsgate/internal/approvals"
	"github.com/FMDigitech/opsgate/internal/audit"
	"github.com/FMDigitech/opsgate/internal/auth"
	"github.com/FMDigitech/opsgate/internal/backup"
	"github.com/FMDigitech/opsgate/internal/config"
	"github.com/FMDigitech/opsgate/internal/credentials"
	"github.com/FMDigitech/opsgate/internal/crypto"
	"github.com/FMDigitech/opsgate/internal/db"
	"github.com/FMDigitech/opsgate/internal/directory"
	"github.com/FMDigitech/opsgate/internal/httpserver"
	"github.com/FMDigitech/opsgate/internal/inventory"
	"github.com/FMDigitech/opsgate/internal/k8s"
	"github.com/FMDigitech/opsgate/internal/monitor"
	"github.com/FMDigitech/opsgate/internal/pve"
	"github.com/FMDigitech/opsgate/internal/runs"
	"github.com/FMDigitech/opsgate/internal/tokens"
	"github.com/FMDigitech/opsgate/internal/users"
	"github.com/jackc/pgx/v5/pgxpool"
)

func main() {
	if len(os.Args) > 1 && (os.Args[1] == "version" || os.Args[1] == "--version") {
		fmt.Println(httpserver.Version)
		return
	}
	if len(os.Args) > 1 && os.Args[1] == "healthcheck" {
		os.Exit(healthcheck())
	}
	if len(os.Args) > 1 && os.Args[1] == "reset-password" {
		if err := resetPassword(os.Args[2:]); err != nil {
			fmt.Fprintln(os.Stderr, "error:", err)
			os.Exit(1)
		}
		return
	}
	if err := run(); err != nil {
		slog.Error("fatal", "error", err)
		os.Exit(1)
	}
}

// resetPassword is the way back in when nobody remembers the admin password:
// `opsgate reset-password <email>` (run it where OpsGate runs, e.g. `docker compose exec opsgate opsgate reset-password …`).
// It prints a new random password once, or uses OPSGATE_NEW_PASSWORD if set. It only works on local accounts.
func resetPassword(args []string) error {
	if len(args) != 1 {
		return errors.New("usage: opsgate reset-password <email>")
	}
	cfg, err := config.Load()
	if err != nil {
		return err
	}
	ctx := context.Background()
	pool, err := connectWithRetry(ctx, cfg.DatabaseURL, slog.Default())
	if err != nil {
		return err
	}
	defer pool.Close()
	repo := users.NewRepository(pool)
	email := strings.ToLower(strings.TrimSpace(args[0]))
	u, err := repo.GetByEmail(ctx, email)
	if err != nil {
		return fmt.Errorf("%s: %w", email, err)
	}
	password := os.Getenv("OPSGATE_NEW_PASSWORD")
	if password == "" {
		b := make([]byte, 18)
		if _, err := rand.Read(b); err != nil {
			return err
		}
		password = base64.RawURLEncoding.EncodeToString(b)
	}
	hash, err := auth.HashPassword(password)
	if err != nil {
		return err
	}
	if err := repo.SetPassword(ctx, u.ID, hash); err != nil {
		return err
	}
	if err := audit.New(pool).Write(ctx, audit.Entry{Actor: "cli", Action: "user.password_reset", Target: u.Email, Outcome: audit.OutcomeOK}); err != nil {
		return err
	}
	fmt.Printf("New password for %s: %s\n", u.Email, password)
	return nil
}

func run() error {
	cfg, err := config.Load()
	if err != nil {
		return err
	}
	log := slog.New(slog.NewTextHandler(os.Stdout, &slog.HandlerOptions{Level: cfg.LogLevel}))
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	pool, err := connectWithRetry(ctx, cfg.DatabaseURL, log)
	if err != nil {
		return err
	}
	defer pool.Close()
	if err := db.Migrate(ctx, pool); err != nil {
		return err
	}

	box, err := crypto.NewBox(crypto.Derive(cfg.MasterKey, "opsgate/credentials/v1"))
	if err != nil {
		return err
	}
	userRepo := users.NewRepository(pool)
	auditLog := audit.New(pool)
	if err := bootstrapAdmin(ctx, userRepo, auditLog, cfg, log); err != nil {
		return err
	}

	authSvc := auth.NewService(userRepo, crypto.Derive(cfg.MasterKey, "opsgate/session/v1"), cfg.SessionTTL)
	realms := directory.NewStore(pool, box)
	authSvc.SetExternal(directory.NewService(realms, userRepo, log))

	credsStore := credentials.NewStore(pool, box)
	invStore := inventory.NewStore(pool)
	hostDialer := httpserver.NewHostDialer(invStore, credsStore, auditLog)
	backupRunner := backup.NewRunner(
		backup.NewStore(pool, box),
		auditLog,
		log,
		hostDialer,
		crypto.Derive(cfg.MasterKey, "opsgate/backups/v1"),
		cfg.DataDir,
	)
	backupRunner.StartScheduler(ctx)

	monitorRunner := monitor.NewRunner(
		monitor.NewStore(pool, box),
		auditLog,
		log,
	)
	backupRunner.OnFailure = func(nctx context.Context, title, msg string) {
		monitorRunner.NotifyEvent(nctx, monitor.EventBackupFailed, title, "critical", msg)
	}
	monitorRunner.StartScheduler(ctx)

	handler := httpserver.New(httpserver.Deps{
		Log:        log,
		Auth:       authSvc,
		Realms:     realms,
		Users:      userRepo,
		Audit:      auditLog,
		Creds:      credsStore,
		Inventory:  invStore,
		Runs:       runs.New(pool),
		Tokens:     tokens.NewStore(pool),
		Approvals:  approvals.NewStore(pool),
		AI:         ai.NewStore(pool, box),
		K8s:        k8s.NewStore(pool, box),
		PVE:        pve.NewStore(pool, box),
		Backups:    backupRunner,
		Monitor:    monitorRunner,
		Box:        box,
		WebDir:     cfg.WebDir,
		AgentDir:   cfg.AgentDir,
		TrustProxy: cfg.TrustProxy,

		InitialAdminFile: cfg.InitialAdminFile(),
		DataDir:          cfg.DataDir,
	})
	srv := &http.Server{
		Addr: cfg.Addr, Handler: handler,
		ReadHeaderTimeout: 10 * time.Second, ReadTimeout: 30 * time.Second,
		WriteTimeout: 60 * time.Second, IdleTimeout: 120 * time.Second,
	}
	go func() {
		<-ctx.Done()
		shutdown, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		srv.Shutdown(shutdown)
	}()
	log.Info("opsgate listening", "addr", cfg.Addr)
	if err := srv.ListenAndServe(); !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return nil
}

// connectWithRetry aspetta PostgreSQL fino a ~30s: con docker compose parte quasi insieme a noi.
func connectWithRetry(ctx context.Context, url string, log *slog.Logger) (*pgxpool.Pool, error) {
	var err error
	for i := 0; i < 15; i++ {
		var pool *pgxpool.Pool
		if pool, err = db.Connect(ctx, url); err == nil {
			return pool, nil
		}
		log.Warn("database not ready, retrying", "error", err)
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(2 * time.Second):
		}
	}
	return nil, err
}

// bootstrapAdmin seeds the first admin only when OPSGATE_ADMIN_PASSWORD is explicitly provided
// (e.g. automated deployments). Otherwise the database starts empty and the first visitor creates
// the administrator account from the web UI.
func bootstrapAdmin(ctx context.Context, repo *users.Repository, aud *audit.Log, cfg *config.Config, l *slog.Logger) error {
	n, err := repo.Count(ctx)
	if err != nil {
		return err
	}
	file := cfg.InitialAdminFile()
	if n > 0 {
		// Remove any legacy generated credentials file from older installs.
		if err := os.Remove(file); err == nil {
			l.Info("initial credentials file removed; if the password is lost run: opsgate reset-password <email>")
		} else if !errors.Is(err, os.ErrNotExist) {
			return err
		}
		return nil
	}
	if cfg.AdminPassword == "" {
		l.Info("no users yet: open the web UI to create the administrator account")
		return nil
	}
	hash, err := auth.HashPassword(cfg.AdminPassword)
	if err != nil {
		return err
	}
	email := strings.ToLower(strings.TrimSpace(cfg.AdminEmail))
	u, err := repo.CreateInitialAdmin(ctx, email, hash)
	if errors.Is(err, users.ErrAlreadySetup) {
		return nil
	}
	if err != nil {
		return err
	}
	if err := aud.Write(ctx, audit.Entry{Actor: "system", Action: "user.bootstrap_admin", Target: u.Email, Outcome: audit.OutcomeOK}); err != nil {
		return err
	}
	l.Info("first admin created from environment", "email", u.Email)
	return nil
}

// healthcheck è usato dall'HEALTHCHECK dell'immagine (che non ha curl).
func healthcheck() int {
	addr := os.Getenv("OPSGATE_ADDR")
	if addr == "" {
		addr = ":8080"
	}
	_, port, err := net.SplitHostPort(addr)
	if err != nil {
		return 1
	}
	c := http.Client{Timeout: 3 * time.Second}
	resp, err := c.Get("http://127.0.0.1:" + port + "/api/health")
	if err != nil || resp.StatusCode != 200 {
		return 1
	}
	return 0
}
