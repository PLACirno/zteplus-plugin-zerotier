package applet

import (
	"context"
	"errors"
	"flag"
	"log"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"sync"
	"syscall"
	"time"
)

// Main is the process entry point for the plugin controller.
func Main() {
	var opt Options
	var listen string
	flag.StringVar(&listen, "listen", "", "HTTP listen address (default 127.0.0.1:$RPKG_ADMIN_PORT or 9116)")
	flag.StringVar(&opt.DataDir, "data-dir", "", "persistent data directory")
	flag.StringVar(&opt.RuntimeDir, "runtime-dir", "", "tmpfs runtime directory")
	flag.StringVar(&opt.LanIP, "lan-ip", "", "router LAN IP")
	flag.StringVar(&opt.LanBridge, "lan-bridge", "", "router LAN bridge interface")
	flag.StringVar(&opt.ZTBinary, "zt-bin", "", "path to the zerotier-one binary")
	flag.StringVar(&opt.PkgDir, "pkg-dir", "", "plugin package root directory")
	flag.BoolVar(&opt.Hooks, "hooks", true, "run network hook scripts")
	flag.Parse()

	if listen == "" {
		listen = "127.0.0.1:" + envOr("RPKG_ADMIN_PORT", "9116")
	}
	opt.DataDir = firstNonEmpty(opt.DataDir, envOr("RPKG_DATA_DIR", "./data"))
	opt.RuntimeDir = firstNonEmpty(opt.RuntimeDir, envOr("RPKG_RUNTIME_DIR", "/tmp/zteplus-zerotier"))
	opt.LanIP = firstNonEmpty(opt.LanIP, envOr("RPKG_LAN_IP", "192.168.5.1"))
	opt.LanBridge = firstNonEmpty(opt.LanBridge, envOr("RPKG_LAN_BRIDGE", "br0"))
	opt.PkgDir = firstNonEmpty(opt.PkgDir, envOr("RPKG_PKG_DIR", "."))
	opt.ZTBinary = firstNonEmpty(opt.ZTBinary, filepath.Join(opt.PkgDir, "bin", "zerotier-one"))
	if abs, err := filepath.Abs(opt.ZTBinary); err == nil {
		opt.ZTBinary = abs
	}
	if abs, err := filepath.Abs(opt.DataDir); err == nil {
		opt.DataDir = abs
	}

	logger := log.New(os.Stderr, "zerotier: ", log.LstdFlags)
	logger.Printf("controller starting: listen=%s data=%s runtime=%s zt=%s", listen, opt.DataDir, opt.RuntimeDir, opt.ZTBinary)

	app := NewApp(opt, logger)
	ctx, cancel := context.WithCancel(context.Background())
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		app.Run(ctx)
	}()

	srv := &http.Server{
		Addr:              listen,
		Handler:           app.Handler(),
		ReadHeaderTimeout: 5 * time.Second,
	}
	errCh := make(chan error, 1)
	go func() { errCh <- srv.ListenAndServe() }()

	sigCh := make(chan os.Signal, 1)
	signal.Notify(sigCh, syscall.SIGINT, syscall.SIGTERM)

	exitCode := 0
	select {
	case <-sigCh:
		logger.Printf("shutdown signal received")
	case err := <-errCh:
		if err != nil && !errors.Is(err, http.ErrServerClosed) {
			logger.Printf("http server error: %v", err)
			exitCode = 1
		}
	}

	cancel()
	shutCtx, shutCancel := context.WithTimeout(context.Background(), 3*time.Second)
	_ = srv.Shutdown(shutCtx)
	shutCancel()
	done := make(chan struct{})
	go func() { wg.Wait(); close(done) }()
	select {
	case <-done:
	case <-time.After(6 * time.Second):
		logger.Printf("supervisor did not stop in time")
	}
	if exitCode != 0 {
		os.Exit(exitCode)
	}
}

func envOr(key, fallback string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return fallback
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if v != "" {
			return v
		}
	}
	return ""
}
