package main

import (
	"context"
	"log"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"sync"
	"syscall"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM, syscall.SIGHUP)
	defer stop()
	runProfiles(ctx, "/config", log.Default(), serveProfile)
}

func runProfiles(ctx context.Context, dir string, logger *log.Logger, serve func(context.Context, profile, *log.Logger) error) {
	logger.Printf("=== Starting awg-proxy (profiles in %s) ===", dir)
	entries, err := os.ReadDir(dir)
	if err != nil {
		logger.Printf("Cannot read profile directory %s: %v", dir, err)
	}
	var workers sync.WaitGroup
	var found bool
	for _, entry := range entries {
		if filepath.Ext(entry.Name()) != ".conf" || !entry.Type().IsRegular() {
			continue
		}
		found = true
		instanceLog := log.New(logger.Writer(), "["+strconv.QuoteToGraphic(entry.Name())+"] ", logger.Flags())
		workers.Go(func() {
			contents, err := os.ReadFile(filepath.Join(dir, entry.Name()))
			if err != nil {
				instanceLog.Printf("Cannot read profile: %v", err)
				return
			}
			p, err := parseProfile(string(contents))
			if err == nil {
				err = serve(ctx, p, instanceLog)
			}
			if err != nil && ctx.Err() == nil {
				instanceLog.Printf("Instance stopped: %v", err)
			}
		})
	}
	if !found && err == nil {
		logger.Printf("No .conf profiles in %s. Waiting for shutdown.", dir)
	}
	<-ctx.Done()
	workers.Wait()
}
