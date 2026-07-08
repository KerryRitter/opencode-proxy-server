package opencode

import (
	"context"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"strings"
	"syscall"
	"time"
)

type SupervisorConfig struct {
	ServerURL        string
	Binary           string
	Hostname         string
	Port             int
	Manage           bool
	StartupTimeout   time.Duration
	LogChildOutput   bool
}

type Supervisor struct {
	cfg     SupervisorConfig
	cmd     *exec.Cmd
	started bool
	adopted bool
}

func NewSupervisor(cfg SupervisorConfig) (*Supervisor, error) {
	if cfg.Binary == "" {
		cfg.Binary = "opencode"
	}
	if cfg.Hostname == "" {
		host, err := hostFromURL(cfg.ServerURL)
		if err != nil {
			return nil, err
		}
		cfg.Hostname = host
	}
	if cfg.Port == 0 {
		port, err := portFromURL(cfg.ServerURL)
		if err != nil {
			return nil, err
		}
		cfg.Port = port
	}
	if cfg.StartupTimeout == 0 {
		cfg.StartupTimeout = 60 * time.Second
	}
	if cfg.ServerURL == "" {
		cfg.ServerURL = fmt.Sprintf("http://%s:%d", cfg.Hostname, cfg.Port)
	}
	return &Supervisor{cfg: cfg}, nil
}

func portFromURL(raw string) (int, error) {
	u, err := url.Parse(raw)
	if err != nil {
		return 0, err
	}
	if u.Port() == "" {
		if u.Scheme == "https" {
			return 443, nil
		}
		return 80, nil
	}
	var port int
	_, err = fmt.Sscanf(u.Port(), "%d", &port)
	if err != nil {
		return 0, fmt.Errorf("parse port from %q: %w", raw, err)
	}
	return port, nil
}

func (s *Supervisor) StartedByProxy() bool { return s.started }
func (s *Supervisor) AdoptedExternal() bool { return s.adopted }

func (s *Supervisor) Ensure(ctx context.Context) error {
	if err := ping(ctx, s.cfg.ServerURL); err == nil {
		s.adopted = true
		log.Printf("[opencode] using existing server at %s", s.cfg.ServerURL)
		return nil
	}
	if !s.cfg.Manage {
		return fmt.Errorf("opencode not reachable at %s (MANAGE_OPENCODE=false)", s.cfg.ServerURL)
	}
	if _, err := exec.LookPath(s.cfg.Binary); err != nil {
		return fmt.Errorf("opencode binary %q not found on PATH", s.cfg.Binary)
	}
	if err := EnsurePortAvailable(ctx, s.cfg.Hostname, s.cfg.Port, s.cfg.ServerURL); err != nil {
		return err
	}

	log.Printf("[opencode] starting %s serve --hostname %s --port %d", s.cfg.Binary, s.cfg.Hostname, s.cfg.Port)
	s.cmd = exec.CommandContext(context.Background(), s.cfg.Binary, "serve",
		"--hostname", s.cfg.Hostname,
		"--port", fmt.Sprintf("%d", s.cfg.Port),
	)
	s.cmd.Env = os.Environ()
	s.cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if s.cfg.LogChildOutput {
		s.cmd.Stdout = os.Stdout
		s.cmd.Stderr = os.Stderr
	} else {
		s.cmd.Stdout = io.Discard
		s.cmd.Stderr = io.Discard
	}
	if err := s.cmd.Start(); err != nil {
		return fmt.Errorf("start opencode serve: %w", err)
	}
	s.started = true

	waitCtx, cancel := context.WithTimeout(ctx, s.cfg.StartupTimeout)
	defer cancel()
	if err := waitForHealthy(waitCtx, s.cfg.ServerURL); err != nil {
		_ = s.Stop()
		return fmt.Errorf("opencode failed to become ready: %w", err)
	}
	log.Printf("[opencode] ready at %s (pid %d)", s.cfg.ServerURL, s.cmd.Process.Pid)
	return nil
}

func (s *Supervisor) Stop() error {
	if !s.started || s.cmd == nil || s.cmd.Process == nil {
		return nil
	}
	pid := s.cmd.Process.Pid
	log.Printf("[opencode] stopping managed server (pid %d)", pid)
	if pgid, err := syscall.Getpgid(pid); err == nil {
		_ = syscall.Kill(-pgid, syscall.SIGTERM)
	} else {
		_ = s.cmd.Process.Signal(syscall.SIGTERM)
	}

	done := make(chan error, 1)
	go func() { done <- s.cmd.Wait() }()
	select {
	case <-done:
		log.Printf("[opencode] stopped")
		return nil
	case <-time.After(10 * time.Second):
		if pgid, err := syscall.Getpgid(pid); err == nil {
			_ = syscall.Kill(-pgid, syscall.SIGKILL)
		} else {
			_ = s.cmd.Process.Kill()
		}
		<-done
		log.Printf("[opencode] killed after timeout")
		return nil
	}
}

func ping(ctx context.Context, baseURL string) error {
	client := &http.Client{Timeout: 2 * time.Second}
	for _, path := range []string{"/global/health", "/health"} {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, strings.TrimRight(baseURL, "/")+path, nil)
		if err != nil {
			return err
		}
		resp, err := client.Do(req)
		if err != nil {
			continue
		}
		resp.Body.Close()
		if resp.StatusCode == http.StatusOK {
			return nil
		}
	}
	return fmt.Errorf("unhealthy")
}

func waitForHealthy(ctx context.Context, baseURL string) error {
	ticker := time.NewTicker(250 * time.Millisecond)
	defer ticker.Stop()
	for {
		if err := ping(ctx, baseURL); err == nil {
			return nil
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-ticker.C:
		}
	}
}

func hostFromURL(raw string) (string, error) {
	u, err := url.Parse(raw)
	if err != nil {
		return "", err
	}
	if u.Hostname() == "" {
		return "127.0.0.1", nil
	}
	return u.Hostname(), nil
}

// EnsurePortAvailable returns nil if we can bind or if an existing opencode answers health checks.
func EnsurePortAvailable(ctx context.Context, hostname string, port int, serverURL string) error {
	if err := ping(ctx, serverURL); err == nil {
		return nil
	}
	ln, err := net.Listen("tcp", fmt.Sprintf("%s:%d", hostname, port))
	if err != nil {
		return fmt.Errorf("port %d unavailable: %w", port, err)
	}
	_ = ln.Close()
	return nil
}
