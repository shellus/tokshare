// tokshare-launcher 是由系统自启服务拉起的轻量守护进程，负责启动 bin/tokshare agent、
// 监控升级后的健康确认并在启动失败/连续崩溃 3 次时自动回退旧版与状态库。
package main

import (
	"context"
	"flag"
	"fmt"
	"io"
	"log"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"

	"tokshare/internal/config"
	"tokshare/internal/ota"
)

func main() {
	homeFlag := flag.String("home", "", "覆盖 TOKSHARE_HOME 目录")
	showVersion := flag.Bool("version", false, "打印版本号")
	flag.Parse()

	if *showVersion {
		fmt.Println(ota.Version)
		return
	}

	root := *homeFlag
	if root == "" {
		var err error
		root, err = config.Home()
		if err != nil {
			fmt.Fprintln(os.Stderr, "无法确定 tokshare 目录:", err)
			os.Exit(1)
		}
	} else {
		if abs, err := filepath.Abs(root); err == nil {
			root = abs
		}
	}
	layout := config.Layout{Root: root}

	var logOut io.Writer = os.Stderr
	if err := os.MkdirAll(layout.Root, 0o700); err == nil {
		if f, err := os.OpenFile(layout.Log(), os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600); err == nil {
			defer f.Close()
			logOut = f
		}
	}
	logger := log.New(logOut, "", log.LstdFlags)

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	launcher := ota.NewLauncher(ota.LauncherOptions{
		Layout: layout,
		Stdout: logOut,
		Stderr: logOut,
		Logf:   logger.Printf,
	})
	if err := launcher.Run(ctx); err != nil {
		logger.Printf("launcher 退出出错: %v", err)
		os.Exit(1)
	}
}
