package main

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"os"
	"time"

	"github.com/edsalkeld/bbmb/server/files"
	"github.com/edsalkeld/bbmb/server/metrics"
	"github.com/edsalkeld/bbmb/server/queue"
	"github.com/edsalkeld/bbmb/server/tcp"
)

const (
	DefaultTCPPort      = 9876
	DefaultMetricsPort  = 9877
	TimeoutScanInterval = 1 * time.Second
	DefaultFileTTL      = 14 * 24 * time.Hour
	FileExpiryInterval  = time.Hour
)

type config struct {
	DB             string
	Sync           bool
	FileTTL        time.Duration
	TCPAddress     string
	MetricsAddress string
}

func main() {
	cfg, err := parseConfig(flag.CommandLine, osArgs())
	if err != nil {
		log.Fatalf("Invalid configuration: %v", err)
	}

	log.Println("Starting BBMB server...")

	manager, err := queue.OpenManager(cfg.DB, cfg.Sync)
	if err != nil {
		log.Fatalf("Open %s: %v", cfg.DB, err)
	}
	defer manager.Close()
	store, err := files.Open(cfg.DB+".files", cfg.Sync)
	if err != nil {
		log.Fatalf("Open file store: %v", err)
	}
	store.StartExpiry(cfg.FileTTL, FileExpiryInterval)
	collector := metrics.NewCollector(manager, store)

	manager.SetTimeoutCallback(func(count int) {
		for i := 0; i < count; i++ {
			collector.IncrMessagesTimedOut()
		}
	})

	manager.StartTimeoutScanner(TimeoutScanInterval)

	go collector.StartServer(cfg.MetricsAddress)

	server := tcp.NewServer(cfg.TCPAddress, manager, store, collector)

	if err := server.Start(); err != nil {
		log.Fatalf("Server error: %v", err)
	}
}

func parseConfig(fs *flag.FlagSet, args []string) (config, error) {
	fs.SetOutput(io.Discard)

	db := fs.String("db", "bbmb.db", "queue database path")
	syncWrites := fs.Bool("sync", false, "sync database writes to disk before replying")
	fileTTL := fs.Duration("file-ttl", DefaultFileTTL, "how long to keep stored files")
	port := fs.Int("port", DefaultTCPPort, "TCP port for the BBMB broker")
	metricsPort := fs.Int("metrics-port", DefaultMetricsPort, "HTTP port for the Prometheus metrics endpoint")

	if err := fs.Parse(args); err != nil {
		return config{}, err
	}

	if err := validatePort(*port, "port"); err != nil {
		return config{}, err
	}
	if err := validatePort(*metricsPort, "metrics-port"); err != nil {
		return config{}, err
	}

	if *fileTTL <= 0 {
		return config{}, errors.New("file-ttl must be positive")
	}

	return config{
		DB: *db, Sync: *syncWrites, FileTTL: *fileTTL,
		TCPAddress:     addressForPort(*port),
		MetricsAddress: addressForPort(*metricsPort),
	}, nil
}

func validatePort(port int, name string) error {
	if port < 1 || port > 65535 {
		return fmt.Errorf("%s must be between 1 and 65535", name)
	}
	return nil
}

func addressForPort(port int) string {
	return fmt.Sprintf(":%d", port)
}

func osArgs() []string {
	return os.Args[1:]
}
