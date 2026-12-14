package main

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"awasgempa/backend/internal/config"
	"awasgempa/backend/internal/evacuation"
	"awasgempa/backend/internal/httpapi"
	"awasgempa/backend/internal/mongostore"
	"awasgempa/backend/internal/regions"
	"go.mongodb.org/mongo-driver/v2/mongo"
	"go.mongodb.org/mongo-driver/v2/mongo/options"
)

func main() {
	logger := slog.New(slog.NewJSONHandler(os.Stderr, nil))
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if reason := run(ctx, os.Args[1:], logger); reason != "" {
		logger.Error(reason)
		stop()
		os.Exit(1)
	}
}

const usage = "usage: awasgempa [serve|migrate|push-worker|push-enable|push-disable]"

func run(ctx context.Context, args []string, logger *slog.Logger) string {
	command := "serve"
	if len(args) > 0 {
		if len(args) != 1 {
			return usage
		}
		command = args[0]
	}
	switch command {
	case "serve", "migrate", "push-worker", "push-enable", "push-disable":
	default:
		return usage
	}
	cfg, err := config.Load(os.Getenv)
	if err != nil {
		logger.Error("invalid_config", "reason", err.Error())
		return "startup_failed"
	}
	var registry *regions.Registry
	if command == "serve" {
		registry, err = regions.Load(cfg.RegionsFile)
		if err != nil {
			return "invalid_region_catalogue"
		}
	}
	var rules *evacuation.Engine
	if command == "serve" {
		if cfg.EvacuationRulesFile != "" {
			rules, err = evacuation.LoadFile(cfg.EvacuationRulesFile)
		} else {
			rules, err = evacuation.Default()
		}
		if err != nil {
			logger.Error("invalid_evacuation_rules", "reason", err.Error())
			return "invalid_evacuation_rules"
		}
		logger.Info("evacuation_rules_loaded", "version", rules.Version())
	}
	client, err := mongo.Connect(options.Client().ApplyURI(cfg.MongoURI).SetConnectTimeout(3 * time.Second).SetServerSelectionTimeout(1500 * time.Millisecond).SetMaxPoolSize(32))
	if err != nil {
		return "invalid_mongo_config"
	}
	defer func() {
		closeCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if client.Disconnect(closeCtx) != nil {
			logger.Warn("mongo_disconnect_incomplete")
		}
	}()
	store := mongostore.New(client.Database(cfg.MongoDB))
	switch command {
	case "migrate":
		migrationCtx, cancel := context.WithTimeout(ctx, 60*time.Second)
		defer cancel()
		if err = store.Migrate(migrationCtx); err != nil {
			return "migration_failed_check_target_privileges_and_index_compatibility"
		}
		if err = store.MigratePush(migrationCtx); err != nil {
			return "push_migration_failed_check_target_privileges_and_indexes"
		}
		logger.Info("backend_schema_ready", "version", "v1")
		return ""
	case "push-worker":
		return runPush(ctx, store, logger)
	case "push-enable", "push-disable":
		control, cancel := context.WithTimeout(ctx, 8*time.Second)
		defer cancel()
		if err := store.SetPushControl(control, command == "push-enable", newPushGeneration(), time.Now()); err != nil {
			return "push_control_update_failed"
		}
		logger.Info("push_control_updated", "enabled", command == "push-enable")
		return ""
	}
	srv := &http.Server{
		Addr: ":" + cfg.Port, Handler: httpapi.New(httpapi.Options{Store: store, Ready: store.Ready, Regions: registry, Evacuation: rules, Origins: cfg.Origins, Logger: logger, Now: time.Now, Push: enrollmentOptions(store)}),
		ReadHeaderTimeout: 3 * time.Second, ReadTimeout: 10 * time.Second, WriteTimeout: 15 * time.Second, IdleTimeout: 60 * time.Second, MaxHeaderBytes: 32 << 10,
	}
	done := make(chan error, 1)
	go func() { done <- srv.ListenAndServe() }()
	logger.Info("http_listening", "port", cfg.Port)
	select {
	case err = <-done:
		if !errors.Is(err, http.ErrServerClosed) {
			return "http_listen_failed"
		}
	case <-ctx.Done():
		shutdown, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		if srv.Shutdown(shutdown) != nil {
			_ = srv.Close()
			return "http_shutdown_incomplete"
		}
	}
	return ""
}
