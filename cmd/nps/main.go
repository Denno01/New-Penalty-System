// Command nps is the New Penalty System server plugin for Assetto Corsa.
//
//	nps -config nps.json
//
// Point acServer's UDP plugin settings at it:
//
//	UDP_PLUGIN_ADDRESS=127.0.0.1:12000   (= server.listen)
//	UDP_PLUGIN_LOCAL_PORT=11000          (= port of server.server_address)
package main

import (
	"context"
	"flag"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"syscall"

	"github.com/Denno01/New-Penalty-System/internal/config"
	"github.com/Denno01/New-Penalty-System/internal/referee"
	"github.com/Denno01/New-Penalty-System/internal/runner"
	"github.com/Denno01/New-Penalty-System/internal/store"
)

var version = "dev"

func main() {
	cfgPath := flag.String("config", "nps.json", "path to the NPS config file")
	check := flag.Bool("check", false, "validate the config file and exit")
	verbose := flag.Bool("v", false, "verbose logging")
	showVersion := flag.Bool("version", false, "print the version and exit")
	flag.Parse()

	if *showVersion {
		fmt.Println("nps", version)
		return
	}
	level := slog.LevelInfo
	if *verbose {
		level = slog.LevelDebug
	}
	log := slog.New(slog.NewTextHandler(os.Stdout, &slog.HandlerOptions{Level: level}))

	cfg, err := config.Load(*cfgPath)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(2)
	}
	if *check {
		fmt.Println("config OK")
		return
	}

	st := store.Store{Dir: cfg.DataDir}
	saveTracks := func(t map[string]config.TrackData) error { return store.WriteJSON(cfg.TracksFile, t) }
	engine := referee.New(cfg, st, log, saveTracks)

	r, err := runner.New(cfg, engine, log)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	log.Info("starting NPS", "version", version, "config", *cfgPath)
	if err := r.Run(ctx); err != nil {
		log.Error("stopped", "err", err)
		os.Exit(1)
	}
	log.Info("NPS stopped")
}
