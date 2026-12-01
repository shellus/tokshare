package main

import (
	"context"
	"crypto/ed25519"
	"errors"
	"flag"
	"fmt"
	"log"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"

	"tokshare/internal/ota"
	"tokshare/internal/server"
)

func init() {
	register("server", "启动 tokshare 服务端（含 release import / backup 子命令）", runServer)
}

func runServer(args []string) error {
	if len(args) > 0 {
		switch args[0] {
		case "release":
			return runServerRelease(args[1:], "")
		case "backup":
			return runServerBackup(args[1:], "")
		}
	}

	fs := flag.NewFlagSet("server", flag.ContinueOnError)
	cfgPath := fs.String("config", "config.yaml", "服务端配置文件路径")
	listenOverride := fs.String("listen", "", "临时覆盖监听地址")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() > 0 {
		switch fs.Arg(0) {
		case "release":
			return runServerRelease(fs.Args()[1:], *cfgPath)
		case "backup":
			return runServerBackup(fs.Args()[1:], *cfgPath)
		default:
			return fmt.Errorf("未知 server 子命令 %q（支持 release import、backup）", fs.Arg(0))
		}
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
	srv.StartOTASyncLoop(ctx)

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

func runServerRelease(args []string, inheritedCfg string) error {
	if len(args) == 0 {
		return errors.New("用法: tokshare server release import [--config config.yaml] [--dir <下载目录>] [--artifacts <产物目录>] <清单路径>")
	}
	switch args[0] {
	case "import":
		return runServerReleaseImport(args[1:], inheritedCfg, nil)
	default:
		return fmt.Errorf("未知 release 子命令 %q（仅支持 import）", args[0])
	}
}

func runServerReleaseImport(args []string, inheritedCfg string, pubKeys []ed25519.PublicKey) error {
	defaultCfg := inheritedCfg
	if defaultCfg == "" {
		defaultCfg = "config.yaml"
	}
	fs := flag.NewFlagSet("server release import", flag.ContinueOnError)
	cfgPath := fs.String("config", defaultCfg, "服务端配置文件路径")
	destDir := fs.String("dir", "", "镜像目标目录（可选，默认读取配置中的 download_dir）")
	artifactDir := fs.String("artifacts", "", "产物所在目录（可选，默认与清单文件同目录）")
	manifestFlag := fs.String("manifest", "", "签名清单路径（也可作为位置参数传入）")
	if err := fs.Parse(args); err != nil {
		return err
	}

	manifestPath := *manifestFlag
	rest := fs.Args()
	if manifestPath == "" && len(rest) > 0 {
		manifestPath = rest[0]
		rest = rest[1:]
	}
	if *artifactDir == "" && len(rest) > 0 {
		*artifactDir = rest[0]
		rest = rest[1:]
	}
	if manifestPath == "" || len(rest) > 0 {
		return errors.New("用法: tokshare server release import [--config config.yaml] [--dir <下载目录>] [--artifacts <产物目录>] <清单路径>")
	}

	targetDir := *destDir
	if targetDir == "" {
		cm, err := server.LoadConfig(*cfgPath)
		if err != nil {
			return err
		}
		targetDir = cm.Current().DownloadDir
	}

	m, err := ota.ImportRelease(manifestPath, *artifactDir, targetDir, pubKeys)
	if err != nil {
		return err
	}
	fmt.Printf("已导入发布包: channel=%s version=%s artifacts=%d -> %s\n", m.Channel, m.Version, len(m.Artifacts), targetDir)
	return nil
}

func runServerBackup(args []string, inheritedCfg string) error {
	defaultCfg := inheritedCfg
	if defaultCfg == "" {
		defaultCfg = "config.yaml"
	}
	fs := flag.NewFlagSet("server backup", flag.ContinueOnError)
	cfgPath := fs.String("config", defaultCfg, "服务端配置文件路径")
	dbOverride := fs.String("db", "", "直接指定源 SQLite 数据库路径（可选，默认读取配置中的 data_dir/tokshare.db）")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() != 1 {
		return errors.New("用法: tokshare server backup [--config config.yaml] [--db <数据库路径>] <备份输出路径>")
	}
	destPath := fs.Arg(0)

	dbPath := *dbOverride
	if dbPath == "" {
		cm, err := server.LoadConfig(*cfgPath)
		if err != nil {
			return err
		}
		dbPath = filepath.Join(cm.Current().DataDir, "tokshare.db")
	}

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
	defer cancel()
	if err := server.BackupDatabase(ctx, dbPath, destPath); err != nil {
		return err
	}
	fmt.Printf("数据库在线备份并校验完成: %s -> %s\n", dbPath, destPath)
	return nil
}
