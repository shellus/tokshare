package diag

import (
	"fmt"
	"os"

	"tokshare/internal/protocol"
)

// FixResult 是一条可自动修复结论的处理结果。
type FixResult struct {
	Code    string
	OK      bool
	Message string
}

// Fix 处理诊断快照中标记为 AutoFix 的结论。只动 tokshare 自己的进程，不改第三方配置。
func Fix(d *protocol.Diagnostics) []FixResult {
	var out []FixResult
	for _, f := range d.Findings {
		if !f.AutoFix {
			continue
		}
		switch f.Code {
		case CodeAppPluginOutdated:
			out = append(out, restartPlugin(d.Plugin))
		}
	}
	return out
}

// restartPlugin 结束旧版插件进程，App sidecar 的 on-failure 策略会用新版本重新拉起。
// 只在状态文件新鲜（未判为停止）时才会产生该结论，降低 PID 被复用的风险。
func restartPlugin(p *protocol.PluginStatus) FixResult {
	res := FixResult{Code: CodeAppPluginOutdated}
	if p == nil || p.PID <= 0 {
		res.Message = "没有插件进程信息，请" + actionRestartApp
		return res
	}
	proc, err := os.FindProcess(p.PID)
	if err == nil {
		err = proc.Kill()
	}
	if err != nil {
		res.Message = fmt.Sprintf("结束插件进程 %d 失败（%v），请%s", p.PID, err, actionRestartApp)
		return res
	}
	res.OK = true
	res.Message = fmt.Sprintf("已结束旧版插件进程 %d，App 会自动用新版本重新拉起；约 1 分钟后再运行 tokshare doctor 确认", p.PID)
	return res
}
