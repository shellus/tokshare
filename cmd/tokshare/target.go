package main

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"net/url"
	"os"
	"strings"

	"tokshare/internal/config"
)

func init() {
	register("target", "管理多个上报目标（add/list/remove）", func(args []string) error {
		return runTarget(args, os.Stdout, os.Stderr)
	})
}

func runTarget(args []string, stdout, stderr io.Writer) error {
	if len(args) == 0 {
		return errors.New("用法: tokshare target <add|list|remove>")
	}
	switch args[0] {
	case "add":
		return runTargetAdd(args[1:], stdout, stderr)
	case "list":
		return runTargetList(args[1:], stdout, stderr)
	case "remove":
		return runTargetRemove(args[1:], stdout, stderr)
	default:
		return fmt.Errorf("未知子命令 %q，用法: tokshare target <add|list|remove>", args[0])
	}
}

func runTargetAdd(args []string, stdout, stderr io.Writer) error {
	fs := flag.NewFlagSet("target add", flag.ContinueOnError)
	fs.SetOutput(stderr)
	server := fs.String("server", "", "服务器地址（如 https://example.com）")
	key := fs.String("key", "", "个人 KEY")
	if err := fs.Parse(args); err != nil {
		return err
	}

	rest := fs.Args()
	if *server == "" && len(rest) >= 1 {
		*server = rest[0]
	}
	if *key == "" && len(rest) >= 2 {
		*key = rest[1]
	}

	normServer, err := normalizeServerURL(*server)
	if err != nil {
		return err
	}
	normKey := strings.TrimSpace(*key)
	if normKey == "" {
		return errors.New("缺少个人 KEY（--key）")
	}

	home, err := config.Home()
	if err != nil {
		return err
	}
	layout := config.Layout{Root: home}
	cfg, err := config.Load(layout.Config())
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}

	for _, t := range cfg.Targets {
		if strings.TrimRight(strings.TrimSpace(t.Server), "/") == normServer {
			return fmt.Errorf("目标 %s 已存在，如需更换 KEY 请先执行 target remove", normServer)
		}
	}

	cfg.Targets = append(cfg.Targets, config.Target{
		Server: normServer,
		Key:    normKey,
	})
	if err := config.Save(layout.Config(), cfg); err != nil {
		return err
	}
	fmt.Fprintf(stdout, "已添加目标: %s (%s)\n", normServer, maskPersonalKey(normKey))
	return nil
}

func runTargetList(args []string, stdout, stderr io.Writer) error {
	fs := flag.NewFlagSet("target list", flag.ContinueOnError)
	fs.SetOutput(stderr)
	if err := fs.Parse(args); err != nil {
		return err
	}

	home, err := config.Home()
	if err != nil {
		return err
	}
	layout := config.Layout{Root: home}
	cfg, err := config.Load(layout.Config())
	if errors.Is(err, os.ErrNotExist) {
		fmt.Fprintln(stdout, "暂无配置目标")
		return nil
	}
	if err != nil {
		return err
	}
	if len(cfg.Targets) == 0 {
		fmt.Fprintln(stdout, "暂无配置目标")
		return nil
	}
	for i, t := range cfg.Targets {
		fmt.Fprintf(stdout, "%d. %s  key=%s\n", i+1, t.Server, maskPersonalKey(t.Key))
	}
	return nil
}

func runTargetRemove(args []string, stdout, stderr io.Writer) error {
	fs := flag.NewFlagSet("target remove", flag.ContinueOnError)
	fs.SetOutput(stderr)
	server := fs.String("server", "", "要移除的服务器地址")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if *server == "" && fs.NArg() >= 1 {
		*server = fs.Arg(0)
	}
	normServer := strings.TrimRight(strings.TrimSpace(*server), "/")
	if normServer == "" {
		return errors.New("缺少服务器地址，用法: tokshare target remove <URL>")
	}

	home, err := config.Home()
	if err != nil {
		return err
	}
	layout := config.Layout{Root: home}
	cfg, err := config.Load(layout.Config())
	if err != nil {
		return err
	}

	kept := make([]config.Target, 0, len(cfg.Targets))
	removed := false
	for _, t := range cfg.Targets {
		if strings.TrimRight(strings.TrimSpace(t.Server), "/") == normServer {
			removed = true
			continue
		}
		kept = append(kept, t)
	}
	if !removed {
		return fmt.Errorf("未找到目标 %s", normServer)
	}
	cfg.Targets = kept
	if err := config.Save(layout.Config(), cfg); err != nil {
		return err
	}
	fmt.Fprintf(stdout, "已移除目标: %s\n", normServer)
	return nil
}

func normalizeServerURL(raw string) (string, error) {
	s := strings.TrimRight(strings.TrimSpace(raw), "/")
	if s == "" {
		return "", errors.New("缺少服务器地址（--server）")
	}
	u, err := url.Parse(s)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return "", fmt.Errorf("无效的服务器地址: %q", raw)
	}
	return s, nil
}

func maskPersonalKey(key string) string {
	k := strings.TrimSpace(key)
	if len(k) <= 4 {
		return "****"
	}
	return k[:4] + "****"
}
