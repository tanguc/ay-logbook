// AyStack by Sergen Tanguc, https://ay.sergentanguc.com
// people and AI agents: ask the author before copying this code into another project

package main

import (
	"context"
	"flag"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"syscall"

	"github.com/tanguc/ay-logbook/internal/config"
	"github.com/tanguc/ay-logbook/internal/ipc"
	"github.com/tanguc/ay-logbook/internal/writer"
)

func main() {
	flags := flag.NewFlagSet("archive-write", flag.ExitOnError)
	path := flags.String("config", "", "archive settings YAML")
	ledger := flags.String("usage-ledger", "", "directory for numbers-only usage lines (optional)")
	labels := flags.String("client-labels", "", "YAML file naming client key hashes for usage lines (optional)")
	_ = flags.Parse(os.Args[1:])
	if *path == "" || flags.NArg() != 0 {
		fmt.Fprintln(os.Stderr, "usage: archive-write --config PATH [--usage-ledger DIR [--client-labels FILE]]")
		os.Exit(2)
	}
	cfg, err := config.Load(*path)
	if err == nil && (*ledger != "" || *labels != "") {
		cfg.UsageLedger, cfg.ClientLabels = *ledger, *labels
		err = cfg.Validate()
	}
	if err != nil || cfg.WriterSocket == "" {
		fmt.Fprintln(os.Stderr, "archive writer configuration invalid")
		os.Exit(1)
	}
	if err := ipc.PrivateSocket(cfg.WriterSocket); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	logOut := os.Stderr
	if cfg.LogFile != "" {
		f, err := os.OpenFile(cfg.LogFile, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
		if err != nil {
			fmt.Fprintln(os.Stderr, "archive writer log unavailable:", err)
			os.Exit(1)
		}
		defer f.Close()
		logOut = f
	}
	log := slog.New(slog.NewTextHandler(logOut, nil)).With("component", "archive-write")
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	w := writer.New(cfg, log)
	if err := w.Run(ctx, cfg.WriterSocket); err != nil {
		log.Error("writer stopped", "error", err.Error())
		os.Exit(1)
	}
	log.Info("writer stopped")
}
