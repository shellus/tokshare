package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"tokshare/internal/server"
)

func init() {
	register("server", "启动 tokshare 服务端", runServer)
}

func runServer(args []string) error {
	fs := flag.NewFlagSet("server", flag.ContinueOnError)
	cfgPath := fs.String("config", "config.yaml", "服务端配置文件路径")
	listenOverride := fs.String("listen", "", "临时覆盖监听地址")
	if err := fs.Parse(args); err != nil {
		return err
	}

	cm, err := server.LoadConfig(*cfgPath)
	if err != nil {
		return err
	}
	cfg := cm.Current()
	listenAddr := cfg.Listen
	if *listenOverride != "" {
		listenAddr = *listenOverride
	}

	srv, err := server.New(server.Options{
		Config: cm,
	})
	if err != nil {
		return err
	}
	defer srv.Close()

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	srv.StartCleanupLoop(ctx, time.Hour)

	httpSrv := &http.Server{
		Addr:              listenAddr,
		Handler:           srv,
		ReadHeaderTimeout: 10 * time.Second,
	}

	errCh := make(chan error, 1)
	go func() {
		log.Printf("tokshare server listening on %s", listenAddr)
		if err := httpSrv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			errCh <- err
		}
		close(errCh)
	}()

	select {
	case err := <-errCh:
		return err
	case <-ctx.Done():
		shutCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		if err := httpSrv.Shutdown(shutCtx); err != nil {
			return fmt.Errorf("关闭服务端失败: %w", err)
		}
		return nil
	}
}
