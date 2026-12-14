package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/signal"
	"runtime/debug"
	"syscall"
	"time"

	"github.com/gosuda/dalgona/llmstub"
)

const (
	defaultListen = "127.0.0.1:18080"
	headerLimit   = 10 * time.Second
	shutdownLimit = 5 * time.Second
)

type config struct {
	listen string
	script string
	key    string
	record string
}

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	code := run(ctx, os.Args[1:], os.Stdout, os.Stderr)
	stop()
	os.Exit(code)
}

func run(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	if len(args) == 1 && args[0] == "--version" {
		version := "(devel)"
		if info, ok := debug.ReadBuildInfo(); ok && info.Main.Version != "" {
			version = info.Main.Version
		}
		fmt.Fprintf(stdout, "llmstub %s\n", version)
		return 0
	}
	cfg, err := parseArgs(args, stdout)
	if errors.Is(err, flag.ErrHelp) {
		return 0
	}
	if err != nil {
		fmt.Fprintf(stderr, "llmstub: %v\n", err)
		return 2
	}
	if err = serve(ctx, cfg, stderr); err != nil {
		fmt.Fprintf(stderr, "llmstub: %v\n", err)
		return 1
	}
	return 0
}

func parseArgs(args []string, stdout io.Writer) (config, error) {
	var cfg config
	flags := flag.NewFlagSet("llmstub", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	flags.StringVar(&cfg.listen, "listen", defaultListen, "address to serve on, host:port")
	flags.StringVar(&cfg.script, "script", "", "script JSON file")
	flags.StringVar(&cfg.key, "key", "", "bearer token the server accepts")
	flags.StringVar(&cfg.record, "record", "", "file that receives one JSON line for each request")
	if err := flags.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			flags.SetOutput(stdout)
			flags.Usage()
		}
		return cfg, err
	}
	if cfg.script == "" {
		return cfg, errors.New("-script is required")
	}
	if cfg.key == "" {
		return cfg, errors.New("-key is required")
	}
	return cfg, nil
}

func serve(ctx context.Context, cfg config, stderr io.Writer) (err error) {
	script, err := loadScript(cfg.script)
	if err != nil {
		return err
	}
	record, err := openRecord(cfg.record)
	if err != nil {
		return err
	}
	if record != nil {
		defer func() { err = errors.Join(err, record.Close()) }()
	}
	listener, err := net.Listen("tcp", cfg.listen)
	if err != nil {
		return err
	}
	fmt.Fprintf(stderr, "llmstub: serving http://%s/v1\n", listener.Addr())
	server := &http.Server{
		Handler:           llmstub.NewHandler(script, llmstub.Options{Key: cfg.key, Record: record, Log: stderr}),
		ReadHeaderTimeout: headerLimit,
	}
	return wait(ctx, server, listener)
}

func loadScript(path string) (llmstub.Script, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return llmstub.Script{}, err
	}
	return llmstub.Parse(path, raw)
}

func openRecord(path string) (io.WriteCloser, error) {
	if path == "" {
		return nil, nil
	}
	return os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
}

func wait(ctx context.Context, server *http.Server, listener net.Listener) error {
	served := make(chan error, 1)
	go func() { served <- server.Serve(listener) }()
	select {
	case err := <-served:
		return err
	case <-ctx.Done():
	}
	shutdown, cancel := context.WithTimeout(context.WithoutCancel(ctx), shutdownLimit)
	defer cancel()
	return server.Shutdown(shutdown)
}
