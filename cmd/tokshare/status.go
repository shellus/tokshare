package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"time"

	"tokshare/internal/agent"
	"tokshare/internal/config"
	"tokshare/internal/diag"
	"tokshare/internal/install"
	"tokshare/internal/model"
	"tokshare/internal/ota"
	"tokshare/internal/protocol"
)

func init() {
	register("status", "显示采集器、账号与各目标上报状态", func(args []string) error {
		return runStatus(args, os.Stdout, os.Stderr)
	})
}

type quotaProbeSummary struct {
	Enabled          bool                    `json:"enabled"`
	StatusLineReady  bool                    `json:"statusline_ready"`
	StatusLineReason string                  `json:"statusline_reason,omitempty"`
	Status           *agent.QuotaProbeStatus `json:"status,omitempty"`
}

type statusOutput struct {
	Home       string             `json:"home"`
	HostID     string             `json:"host_id,omitempty"`
	Version    string             `json:"version"`
	Update     config.Update      `json:"update"`
	ConfigOK   bool               `json:"config_ok"`
	StateDBOK  bool               `json:"state_db_ok"`
	QuotaProbe *quotaProbeSummary `json:"quota_probe,omitempty"`
	Report     *agent.LocalReport `json:"report,omitempty"`
	// Diagnostics 与随心跳上报的诊断快照同源（diag.Collect）。
	Diagnostics      *protocol.Diagnostics `json:"diagnostics,omitempty"`
	DiagnosticsError string                `json:"diagnostics_error,omitempty"`
}

// diagSource 组装诊断来源；额度探针开关每次从配置文件读取，以反映运行中的修改。
func diagSource(layout config.Layout, store *agent.Store, agentVersion string) diag.Source {
	enabled := true
	if c, err := config.Load(layout.Config()); err == nil {
		enabled = c.QuotaProbeEnabled()
	}
	return diag.Source{Layout: layout, Store: store, AgentVersion: agentVersion, QuotaProbeEnabled: enabled}
}

func runStatus(args []string, stdout, stderr io.Writer) error {
	fs := flag.NewFlagSet("status", flag.ContinueOnError)
	fs.SetOutput(stderr)
	asJSON := fs.Bool("json", false, "以 JSON 格式输出")
	if err := fs.Parse(args); err != nil {
		return err
	}

	out, err := collectStatusOutput(context.Background())
	if err != nil {
		return err
	}

	if *asJSON {
		enc := json.NewEncoder(stdout)
		enc.SetIndent("", "  ")
		return enc.Encode(out)
	}

	fmt.Fprintf(stdout, "tokshare %s\n", out.Version)
	fmt.Fprintf(stdout, "目录: %s\n", out.Home)
	if !out.ConfigOK {
		fmt.Fprintln(stdout, "配置: 尚未初始化（请运行 install 或 target add）")
		return nil
	}
	fmt.Fprintf(stdout, "主机 ID: %s\n", out.HostID)
	if d := out.Diagnostics; d != nil && len(d.Findings) > 0 {
		fmt.Fprintf(stdout, "诊断: 有 %d 项需要留意，运行 tokshare doctor 查看处理方法\n", len(d.Findings))
	}
	fmt.Fprintf(stdout, "更新策略: %s（通道 %s）\n", out.Update.Policy, out.Update.Channel)
	printQuotaProbeStatusLine(stdout, out.QuotaProbe)

	if !out.StateDBOK || out.Report == nil {
		fmt.Fprintln(stdout, "状态库: 尚未创建（agent 尚未运行）")
		return nil
	}
	rep := out.Report
	if absInt64(rep.ClockOffsetMS) > 2*60*1000 {
		fmt.Fprintf(stdout, "时钟偏差: %dms（警告：超过 2 分钟）\n", rep.ClockOffsetMS)
	} else {
		fmt.Fprintf(stdout, "时钟偏差: %dms\n", rep.ClockOffsetMS)
	}

	fmt.Fprintln(stdout, "\n采集器:")
	for _, c := range rep.Clients {
		fmt.Fprintf(stdout, "  %-16s 事件=%d token=%d 解析失败=%d 最近事件=%s\n",
			c.Client, c.Events, c.TotalTokens, c.ParseErrors, formatTS(c.LastEventAt))
	}

	fmt.Fprintln(stdout, "\n已发现账号:")
	if len(rep.Accounts) == 0 {
		fmt.Fprintln(stdout, "  （无）")
	} else {
		for _, a := range rep.Accounts {
			fmt.Fprintf(stdout, "  [%s/%s] %s  事件=%d token=%d\n",
				a.Account.Provider, a.Account.Kind, a.Account.Label, a.Events, a.TotalTokens)
		}
	}

	fmt.Fprintln(stdout, "\n上报目标:")
	if len(rep.Targets) == 0 {
		fmt.Fprintln(stdout, "  （未配置目标）")
	} else {
		for _, t := range rep.Targets {
			state := targetStateLabel(t)
			fmt.Fprintf(stdout, "  %s  状态=%s 待发=%d 已确认=%d 被拒=%d 最近成功=%s\n",
				t.Server, state, t.Pending, t.Acked, t.Rejected, formatTS(t.LastSuccessAt))
			if t.LastError != "" {
				fmt.Fprintf(stdout, "    最近错误(%s): %s (连续失败 %d 次, 下次重试 %s)\n",
					formatTS(t.LastErrorAt), t.LastError, t.ConsecutiveFailures, formatTS(t.NextRetryAt))
			}
			if t.LatestVersion != "" && t.LatestVersion != out.Version {
				fmt.Fprintf(stdout, "    可用新版本: %s\n", t.LatestVersion)
			}
		}
	}
	return nil
}

func collectStatusOutput(ctx context.Context) (*statusOutput, error) {
	home, err := config.Home()
	if err != nil {
		return nil, err
	}
	layout := config.Layout{Root: home}
	out := &statusOutput{
		Home:    home,
		Version: ota.Version,
	}

	cfg, err := config.Load(layout.Config())
	if errors.Is(err, os.ErrNotExist) {
		return out, nil
	}
	if err != nil {
		return nil, err
	}
	out.ConfigOK = true
	out.HostID = cfg.HostID
	out.Update = cfg.Update
	slReady, slReason := install.IsStatusLineIntegrated(layout, model.ClientAntigravityCLI)
	out.QuotaProbe = &quotaProbeSummary{
		Enabled:          cfg.QuotaProbeEnabled(),
		StatusLineReady:  slReady,
		StatusLineReason: slReason,
	}

	store, err := agent.OpenStoreReadOnly(layout.StateDB())
	if errors.Is(err, os.ErrNotExist) {
		return out, nil
	}
	if err != nil {
		return nil, err
	}
	defer store.Close()

	rep, err := store.LocalReport(ctx, cfg.Targets)
	if err != nil {
		return nil, err
	}
	out.StateDBOK = true
	out.Report = rep
	if d, err := diag.Collect(ctx, diagSource(layout, store, ota.Version), time.Now()); err == nil {
		out.Diagnostics = d
	} else {
		out.DiagnosticsError = err.Error()
	}
	if rep.QuotaProbe != nil {
		out.QuotaProbe.Status = rep.QuotaProbe
	}
	return out, nil
}

func printQuotaProbeStatusLine(w io.Writer, qp *quotaProbeSummary) {
	if qp == nil {
		return
	}
	if !qp.Enabled {
		fmt.Fprintln(w, "额度探针: 已关闭")
		return
	}
	if !qp.StatusLineReady {
		fmt.Fprintf(w, "额度探针: 开启（未激活：%s）\n", qp.StatusLineReason)
		return
	}
	if qp.Status == nil || qp.Status.LastAttemptAt == 0 {
		fmt.Fprintln(w, "额度探针: 开启  最近探测=-  结果=尚未触发")
		return
	}
	st := qp.Status
	if st.LastResult == agent.ProbeResultOK {
		fmt.Fprintf(w, "额度探针: 开启  最近探测=%s  结果=成功（%d 条观测）\n",
			formatTS(st.LastAttemptAt), st.LastObsCount)
		return
	}
	detail := st.LastError
	if detail != "" {
		detail += "，"
	}
	fmt.Fprintf(w, "额度探针: 开启  最近探测=%s  结果=%s（%s连续失败 %d 次，下次允许 %s）\n",
		formatTS(st.LastAttemptAt), probeResultLabel(st.LastResult), detail, st.ConsecutiveFailures, formatTS(st.NextAllowedAt))
}

func probeResultLabel(res string) string {
	switch res {
	case agent.ProbeResultOK:
		return "成功"
	case agent.ProbeResultTimeout:
		return "超时"
	case agent.ProbeResultAgyNotFound:
		return "未找到 agy"
	case agent.ProbeResultExited:
		return "提前退出"
	case agent.ProbeResultError:
		return "错误"
	default:
		if res == "" {
			return "尚未触发"
		}
		return res
	}
}

func targetStateLabel(t agent.TargetStatus) string {
	if t.LastError != "" && t.ConsecutiveFailures > 0 {
		return "错误"
	}
	if t.LastSuccessAt == 0 {
		return "未连接"
	}
	if t.Backfilling {
		return "补录中"
	}
	return "正常"
}

func formatTS(ms int64) string {
	if ms <= 0 {
		return "-"
	}
	return time.UnixMilli(ms).Local().Format("2006-01-02 15:04:05")
}

func absInt64(v int64) int64 {
	if v < 0 {
		return -v
	}
	return v
}
