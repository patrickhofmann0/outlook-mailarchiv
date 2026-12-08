package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"runtime/debug"
	"strings"
	"syscall"
	"time"
	_ "time/tzdata"

	"github.com/mailarchiv/outlook-mailarchiv/internal/config"
	"github.com/mailarchiv/outlook-mailarchiv/internal/db"
	"github.com/mailarchiv/outlook-mailarchiv/internal/graph"
	"github.com/mailarchiv/outlook-mailarchiv/internal/server"
	"github.com/mailarchiv/outlook-mailarchiv/internal/syncer"
)

func main() {
	cfg := config.Load()
	if len(os.Args) > 1 && os.Args[1] == "healthcheck" {
		os.Exit(healthcheck(cfg))
	}
	if os.Getenv("GOMEMLIMIT") == "" && cfg.MemLimitMB > 0 {
		debug.SetMemoryLimit(cfg.MemLimitMB << 20)
	}

	d, err := db.Open(cfg.DataDir)
	if err != nil {
		slog.Error("database", "err", err)
		os.Exit(1)
	}
	defer d.Close()

	oauth := &graph.OAuth{ClientID: cfg.ClientID, Authority: cfg.Authority, HTTP: graph.NewHTTPClient()}
	sy := syncer.New(d, oauth, cfg.DataDir, cfg.SyncInterval)

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	go sy.Run(ctx)

	srv := &http.Server{
		Addr:              cfg.ListenAddr,
		Handler:           server.New(cfg, d, oauth, sy),
		ReadHeaderTimeout: 15 * time.Second,
		IdleTimeout:       2 * time.Minute,
	}
	go func() {
		<-ctx.Done()
		sctx, c := context.WithTimeout(context.Background(), 10*time.Second)
		defer c()
		srv.Shutdown(sctx)
	}()
	if cfg.ClientID == "" {
		slog.Warn("CLIENT_ID is not set – adding Microsoft accounts is disabled (see README)")
	}
	slog.Info("listening", "addr", cfg.ListenAddr, "data", cfg.DataDir)
	if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
		slog.Error("server", "err", err)
		os.Exit(1)
	}
}

func healthcheck(cfg *config.Config) int {
	addr := cfg.ListenAddr
	if strings.HasPrefix(addr, ":") {
		addr = "127.0.0.1" + addr
	}
	c := http.Client{Timeout: 3 * time.Second}
	resp, err := c.Get("http://" + addr + "/healthz")
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	resp.Body.Close()
	if resp.StatusCode != 200 {
		return 1
	}
	return 0
}
