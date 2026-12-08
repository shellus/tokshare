package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"

	"tokshare/internal/diag"
	"tokshare/internal/model"
	"tokshare/internal/protocol"
)

func init() {
	register("doctor", "诊断本地状态库并输出各客户端统计、归属分布与目标状态", func(args []string) error {
		return runDoctor(args, os.Stdout, os.Stderr)
	})
}

func runDoctor(args []string, stdout, stderr io.Writer) error {
	fs := flag.NewFlagSet("doctor", flag.ContinueOnError)
	fs.SetOutput(stderr)
	asJSON := fs.Bool("json", false, "以 JSON 格式输出")
	fix := fs.Bool("fix", false, "自动处理可修复的问题（只动 tokshare 自己的进程）")
	if err := fs.Parse(args); err != nil {
		return err
	}

	out, err := collectStatusOutput(context.Background())
	if err != nil {
		return err
	}

	if *fix {
		if out.Diagnostics == nil {
			fmt.Fprintln(stdout, "无法生成诊断（agent 尚未运行），没有可处理的问题")
			return nil
		}
		results := diag.Fix(out.Diagnostics)
		if len(results) == 0 {
			fmt.Fprintln(stdout, "没有可以自动修复的问题；需要手动处理的事项见 tokshare doctor")
			return nil
		}
		for _, r := range results {
			mark := "✓"
			if !r.OK {
				mark = "✗"
			}
			fmt.Fprintf(stdout, "%s %s\n", mark, r.Message)
		}
		return nil
	}

	if *asJSON {
		enc := json.NewEncoder(stdout)
		enc.SetIndent("", "  ")
		return enc.Encode(out)
	}

	fmt.Fprintf(stdout, "tokshare doctor (%s)\n", out.Version)
	if out.DiagnosticsError != "" {
		fmt.Fprintf(stdout, "\n诊断生成失败: %s\n", out.DiagnosticsError)
	}
	printFindings(stdout, out.Diagnostics)
	printPluginDoctor(stdout, out.Diagnostics)
	fmt.Fprintf(stdout, "\n目录: %s\n", out.Home)
	fmt.Fprintf(stdout, "配置: %v\n", okText(out.ConfigOK))
	if out.ConfigOK {
		fmt.Fprintf(stdout, "主机 ID: %s\n", out.HostID)
	}
	if !out.StateDBOK || out.Report == nil {
		fmt.Fprintln(stdout, "状态库: 不存在（尚未运行 agent）")
		return nil
	}

	rep := out.Report
	fmt.Fprintf(stdout, "状态库完整性: %s\n", rep.QuickCheck)
	fmt.Fprintf(stdout, "安装时间: %s\n", formatTS(rep.InstalledAt))
	fmt.Fprintf(stdout, "时钟偏差: %dms\n", rep.ClockOffsetMS)
	fmt.Fprintf(stdout, "本机合计: 事件=%d token=%d 配额观测=%d\n", rep.TotalEvents, rep.TotalTokens, rep.TotalObs)
	printQuotaProbeDoctor(stdout, out.QuotaProbe)

	fmt.Fprintln(stdout, "\n各客户端本机统计:")
	for _, c := range rep.Clients {
		fmt.Fprintf(stdout, "  %s:\n", c.Client)
		fmt.Fprintf(stdout, "    事件=%d（已删除=%d 更正=%d） 解析失败=%d 最近事件=%s\n",
			c.Events, c.Deleted, c.Corrected, c.ParseErrors, formatTS(c.LastEventAt))
		fmt.Fprintf(stdout, "    Token 合计=%d (input=%d cache_read=%d cache_write_5m=%d cache_write_1h=%d output=%d reasoning=%d)\n",
			c.TotalTokens, c.Tokens.Input, c.Tokens.CacheRead, c.Tokens.CacheWrite5m, c.Tokens.CacheWrite1h, c.Tokens.Output, c.Tokens.Reasoning)
		fmt.Fprintf(stdout, "    账号归属分布: exact=%d inferred=%d manual=%d unknown=%d\n",
			c.Distribution[model.ConfidenceExact],
			c.Distribution[model.ConfidenceInferred],
			c.Distribution[model.ConfidenceManual],
			c.Distribution[model.ConfidenceUnknown],
		)
	}

	fmt.Fprintln(stdout, "\n账号统计:")
	if len(rep.Accounts) == 0 {
		fmt.Fprintln(stdout, "  （无）")
	} else {
		for _, a := range rep.Accounts {
			fmt.Fprintf(stdout, "  %s [%s/%s] 事件=%d token=%d\n",
				a.Account.Label, a.Account.Provider, a.Account.Kind, a.Events, a.TotalTokens)
		}
	}

	fmt.Fprintln(stdout, "\n各目标状态:")
	if len(rep.Targets) == 0 {
		fmt.Fprintln(stdout, "  （未配置目标）")
	} else {
		for _, t := range rep.Targets {
			fmt.Fprintf(stdout, "  %s:\n", t.Server)
			fmt.Fprintf(stdout, "    状态=%s 待发=%d 已确认=%d 被拒=%d 补录中=%v\n",
				targetStateLabel(t), t.Pending, t.Acked, t.Rejected, t.Backfilling)
			fmt.Fprintf(stdout, "    最近成功=%s 最近对账=%s 时钟偏差=%dms\n",
				formatTS(t.LastSuccessAt), formatTS(t.LastReconcileAt), t.ClockOffsetMS)
			if t.LastError != "" {
				fmt.Fprintf(stdout, "    最近错误(%s): %s (连续失败=%d 下次重试=%s)\n",
					formatTS(t.LastErrorAt), t.LastError, t.ConsecutiveFailures, formatTS(t.NextRetryAt))
			}
		}
	}
	return nil
}

func printFindings(w io.Writer, d *protocol.Diagnostics) {
	if d == nil {
		return
	}
	fmt.Fprintln(w, "\n诊断结论:")
	if len(d.Findings) == 0 {
		fmt.Fprintln(w, "  未发现问题")
		return
	}
	labels := map[string]string{diag.LevelError: "错误", diag.LevelWarn: "注意", diag.LevelInfo: "提示"}
	for _, f := range d.Findings {
		fmt.Fprintf(w, "  [%s] %s\n", labels[f.Level], f.Message)
		if f.Action != "" {
			fmt.Fprintf(w, "         处理: %s\n", f.Action)
		}
	}
	fmt.Fprintln(w, "  （以上诊断同时随心跳上报，本人与站点管理员可在网页「主机」页查看）")
}

func printPluginDoctor(w io.Writer, d *protocol.Diagnostics) {
	if d == nil || d.Plugin == nil {
		return
	}
	p := d.Plugin
	fmt.Fprintln(w, "\nAntigravity App 账号插件:")
	fmt.Fprintf(w, "  版本=%s 进程=%d 启动=%s 最近更新=%s 最近写入=%s\n",
		p.Version, p.PID, formatTS(p.StartedAt), formatTS(p.UpdatedAt), formatTS(p.LastRecordAt))
	if p.Account != "" {
		fmt.Fprintf(w, "  账号=%s 套餐=%s\n", p.Account, p.PlanTier)
	}
	for _, c := range p.Calls {
		res := "成功"
		if c.Error != "" {
			res = "失败: " + c.Error
		}
		fmt.Fprintf(w, "  %s HTTP=%d 账号=%v 观测=%d %s\n", c.Endpoint, c.HTTPStatus, c.Account, c.Observations, res)
	}
}

func okText(ok bool) string {
	if ok {
		return "正常"
	}
	return "缺失"
}

func printQuotaProbeDoctor(w io.Writer, qp *quotaProbeSummary) {
	if qp == nil {
		return
	}
	fmt.Fprintln(w, "\n额度探针（Antigravity CLI）:")
	cfgText := "开启"
	if !qp.Enabled {
		cfgText = "已关闭"
	}
	slText := "已接入"
	if !qp.StatusLineReady {
		slText = "未接入"
		if qp.StatusLineReason != "" {
			slText += "（" + qp.StatusLineReason + "）"
		}
	}
	fmt.Fprintf(w, "  配置=%s  statusLine=%s\n", cfgText, slText)
	if qp.Status == nil || qp.Status.LastAttemptAt == 0 {
		fmt.Fprintln(w, "  最近探测=-  结果=尚未触发")
		return
	}
	st := qp.Status
	fmt.Fprintf(w, "  最近探测=%s  最近成功=%s  结果=%s  观测=%d\n",
		formatTS(st.LastAttemptAt), formatTS(st.LastSuccessAt), probeResultLabel(st.LastResult), st.LastObsCount)
	if st.LastError != "" || st.ConsecutiveFailures > 0 {
		fmt.Fprintf(w, "  最近错误=%s  连续失败=%d  下次允许=%s\n",
			st.LastError, st.ConsecutiveFailures, formatTS(st.NextAllowedAt))
	}
}
