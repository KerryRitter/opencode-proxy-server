package main

import (
	"context"
	"flag"
	"fmt"
	"log"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"syscall"
	"time"

	"opencode-proxy-server/internal/config"
	"opencode-proxy-server/internal/opencode"
	"opencode-proxy-server/internal/proxy"
)

func main() {
	configPath := flag.String("config", "config.json", "path to config.json")
	showVersion := flag.Bool("version", false, "print version and exit")
	flag.Parse()

	if *showVersion {
		log.Printf("opencode-proxy-server %s", proxy.Version)
		return
	}

	cfg, err := config.Load(*configPath)
	if err != nil {
		log.Fatalf("config: %v", err)
	}

	host, port, err := hostPortFromURL(cfg.OpencodeServerURL)
	if err != nil {
		log.Fatalf("config: OPENCODE_SERVER_URL: %v", err)
	}

	logChild := cfg.OpencodeLogChild || cfg.Debug
	supervisor, err := opencode.NewSupervisor(opencode.SupervisorConfig{
		ServerURL:      cfg.OpencodeServerURL,
		Binary:         cfg.OpencodeBinary,
		Hostname:       host,
		Port:           port,
		Manage:         cfg.ManageOpencode,
		StartupTimeout: time.Duration(cfg.OpencodeStartupTimeout) * time.Second,
		LogChildOutput: logChild,
	})
	if err != nil {
		log.Fatalf("opencode supervisor: %v", err)
	}

	startCtx, startCancel := context.WithTimeout(context.Background(), time.Duration(cfg.OpencodeStartupTimeout)*time.Second)
	defer startCancel()
	if err := supervisor.Ensure(startCtx); err != nil {
		log.Fatalf("opencode: %v", err)
	}
	defer func() {
		if err := supervisor.Stop(); err != nil {
			log.Printf("[opencode] stop error: %v", err)
		}
	}()

	srv := proxy.New(cfg)
	addr := cfg.BindHost + ":" + itoa(cfg.Port)

	httpSrv := &http.Server{
		Addr:              addr,
		Handler:           srv.Handler(),
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       time.Duration(cfg.RequestTimeoutSecs) * time.Second,
		WriteTimeout:      time.Duration(cfg.RequestTimeoutSecs) * time.Second,
		IdleTimeout:       120 * time.Second,
	}

	go func() {
		log.Printf("[proxy] opencode-proxy-server %s listening on http://%s", proxy.Version, addr)
		log.Printf("[proxy] opencode backend: %s (managed=%v adopted=%v)", cfg.OpencodeServerURL, supervisor.StartedByProxy(), supervisor.AdoptedExternal())
		log.Printf("[proxy] workspace: %s", cfg.WorkspaceDirectory)
		log.Printf("[proxy] agent=%s disable_tools=%v max_concurrent=%d timeout=%ds",
			cfg.OpencodeAgent, cfg.DisableTools, cfg.MaxConcurrent, cfg.RequestTimeoutSecs)
		if cfg.APIKey == "" {
			log.Printf("[proxy] warning: API_KEY not set; server is unsecured")
		}
		if err := httpSrv.ListenAndServe(); err != nil && err != http.ErrServerClosed {
			log.Fatalf("server: %v", err)
		}
	}()

	stop := make(chan os.Signal, 1)
	signal.Notify(stop, syscall.SIGINT, syscall.SIGTERM)
	<-stop

	log.Println("[proxy] shutting down")
	ctx, cancel := context.WithTimeout(context.Background(), time.Duration(cfg.ShutdownTimeoutSecs)*time.Second)
	defer cancel()
	if err := httpSrv.Shutdown(ctx); err != nil {
		log.Printf("[proxy] shutdown error: %v", err)
	}
}

func hostPortFromURL(raw string) (string, int, error) {
	u, err := url.Parse(raw)
	if err != nil {
		return "", 0, err
	}
	host := u.Hostname()
	if host == "" {
		host = "127.0.0.1"
	}
	portStr := u.Port()
	if portStr == "" {
		if u.Scheme == "https" {
			return host, 443, nil
		}
		return host, 80, nil
	}
	var port int
	if _, err := fmt.Sscanf(portStr, "%d", &port); err != nil {
		return "", 0, fmt.Errorf("parse port: %w", err)
	}
	return host, port, nil
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	var digits []byte
	for n > 0 {
		digits = append([]byte{byte('0' + n%10)}, digits...)
		n /= 10
	}
	return string(digits)
}
