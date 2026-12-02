// Package attribution 实现唯一的账号归属与中途换账号判定逻辑。
// 规则见 docs/dev-spec/collectors.md“账号归属”与“中途换账号”。
package attribution

import (
	"sort"

	"tokshare/internal/collect"
	"tokshare/internal/model"
)

const SevenDaysMS int64 = 7 * 24 * 60 * 60 * 1000

// TimelineSource 标识账号时间线条目的来源。
type TimelineSource string

const (
	SourcePoll      TimelineSource = "poll"       // agent 10 秒轮询 AccountSource
	SourcePlugin    TimelineSource = "plugin"     // 客户端插件观测（如 Antigravity App sidecar）
	SourceSwitchLog TimelineSource = "switch_log" // 客户端切换日志（如 Antigravity CLI applyAuthResult）
	SourceGap       TimelineSource = "gap"        // agent 停止期间账号变化且无切换日志的未知区间
)

// TimelineEntry 表示某客户端在某时刻的账号状态变化。
// AccountKey 为空表示登出或停止期间未知区间（SourceGap）。
type TimelineEntry struct {
	Client     model.Client
	At         int64
	AccountKey string
	Source     TimelineSource
}

// ManualRule 表示用户对某客户端某时间段 unknown 用量的手动指定（如安装时“最近 7 天”确认）。
type ManualRule struct {
	Client     model.Client
	FromTS     int64
	ToTS       int64
	AccountKey string
}

// NewRecent7DaysRule 构造“最近 7 天是否一直用当前账号”的本机 manual 规则。
func NewRecent7DaysRule(client model.Client, accountKey string, nowMS int64) ManualRule {
	return ManualRule{
		Client:     client,
		FromTS:     nowMS - SevenDaysMS,
		ToTS:       nowMS,
		AccountKey: accountKey,
	}
}

// State 是归属计算所需的只读快照。
type State struct {
	InstalledAt     int64
	FollowsSwitch   map[model.Client]bool // 各客户端在会话中换账号时，旧会话是否跟随新账号
	SessionAccounts []collect.SessionAccount
	Timeline        []TimelineEntry
	ManualRules     []ManualRule
	// ExtraPostInstallAccounts 可补充安装后见过的账号（例如来自 AccountHint）。
	ExtraPostInstallAccounts map[model.Client][]string
}

// ObsDecision 表示对一条配额观测的归属结论。
type ObsDecision int

const (
	ObsResolved ObsDecision = iota // 已确定账号，可入库上报
	ObsUnknown                     // 暂无法确定账号（未发生切换），待后续确定
	ObsDiscard                     // 来自切换前已开始的旧会话，切换后必须丢弃
)

// Resolver 基于 State 快照执行归属规则 1-5 与中途换账号判定。
type Resolver struct {
	installedAt       int64
	followsSwitch     map[model.Client]bool
	sessionAccounts   map[sessionKey][]collect.SessionAccount
	pollAndGap        map[model.Client][]TimelineEntry
	switchLogs        map[model.Client][]TimelineEntry
	switchMoments     map[model.Client][]int64 // 发生真实切换或未知缺口的时刻（升序）
	postInstallSingle map[model.Client]string  // 仅当安装后该客户端只出现过恰好一个账号时有值
	manualRules       map[model.Client][]ManualRule
}

type sessionKey struct {
	client    model.Client
	sessionID string
}

// NewResolver 构造归属解析器。
func NewResolver(st State) *Resolver {
	r := &Resolver{
		installedAt:       st.InstalledAt,
		followsSwitch:     make(map[model.Client]bool, len(st.FollowsSwitch)),
		sessionAccounts:   make(map[sessionKey][]collect.SessionAccount),
		pollAndGap:        make(map[model.Client][]TimelineEntry),
		switchLogs:        make(map[model.Client][]TimelineEntry),
		switchMoments:     make(map[model.Client][]int64),
		postInstallSingle: make(map[model.Client]string),
		manualRules:       make(map[model.Client][]ManualRule),
	}
	for c, f := range st.FollowsSwitch {
		r.followsSwitch[c] = f
	}

	postInstallSeen := make(map[model.Client]map[string]struct{})
	addPostInstall := func(c model.Client, at int64, key string) {
		if st.InstalledAt <= 0 || key == "" || at < st.InstalledAt {
			return
		}
		if postInstallSeen[c] == nil {
			postInstallSeen[c] = make(map[string]struct{})
		}
		postInstallSeen[c][key] = struct{}{}
	}

	for c, keys := range st.ExtraPostInstallAccounts {
		for _, k := range keys {
			if k != "" && st.InstalledAt > 0 {
				if postInstallSeen[c] == nil {
					postInstallSeen[c] = make(map[string]struct{})
				}
				postInstallSeen[c][k] = struct{}{}
			}
		}
	}

	for _, sa := range st.SessionAccounts {
		if sa.SessionID == "" || sa.Account.Key == "" {
			continue
		}
		k := sessionKey{client: sa.Client, sessionID: sa.SessionID}
		r.sessionAccounts[k] = append(r.sessionAccounts[k], sa)
		addPostInstall(sa.Client, sa.At, sa.Account.Key)
	}
	for k := range r.sessionAccounts {
		s := r.sessionAccounts[k]
		sort.SliceStable(s, func(i, j int) bool { return s[i].At < s[j].At })
	}

	allTimelineByClient := make(map[model.Client][]TimelineEntry)
	for _, te := range st.Timeline {
		allTimelineByClient[te.Client] = append(allTimelineByClient[te.Client], te)
		switch te.Source {
		case SourceSwitchLog:
			r.switchLogs[te.Client] = append(r.switchLogs[te.Client], te)
		default:
			r.pollAndGap[te.Client] = append(r.pollAndGap[te.Client], te)
		}
		addPostInstall(te.Client, te.At, te.AccountKey)
	}

	for c, entries := range r.pollAndGap {
		sort.SliceStable(entries, func(i, j int) bool { return entries[i].At < entries[j].At })
		r.pollAndGap[c] = entries
	}
	for c, entries := range r.switchLogs {
		sort.SliceStable(entries, func(i, j int) bool { return entries[i].At < entries[j].At })
		r.switchLogs[c] = entries
	}

	// 计算每个客户端的真实切换时刻（用于规则 1 后向查找、跟随切换失效与观测丢弃）。
	for c, entries := range allTimelineByClient {
		sort.SliceStable(entries, func(i, j int) bool {
			if entries[i].At != entries[j].At {
				return entries[i].At < entries[j].At
			}
			// 同一时刻优先让 gap 在前，确保被识别为切换。
			return sourceOrder(entries[i].Source) < sourceOrder(entries[j].Source)
		})
		var prevKey string
		var hasPrev bool
		var moments []int64
		for _, e := range entries {
			if e.Source == SourceGap {
				moments = append(moments, e.At)
				hasPrev = true
				prevKey = ""
				continue
			}
			if hasPrev && e.AccountKey != prevKey {
				moments = append(moments, e.At)
			}
			hasPrev = true
			prevKey = e.AccountKey
		}
		r.switchMoments[c] = moments
	}

	// 规则 4：安装后只出现过恰好一个账号。
	for c, seen := range postInstallSeen {
		if len(seen) == 1 {
			for k := range seen {
				r.postInstallSingle[c] = k
			}
		}
	}

	for _, mr := range st.ManualRules {
		if mr.AccountKey == "" {
			continue
		}
		r.manualRules[mr.Client] = append(r.manualRules[mr.Client], mr)
	}

	return r
}

func sourceOrder(s TimelineSource) int {
	switch s {
	case SourceGap:
		return 0
	case SourceSwitchLog:
		return 1
	default:
		return 2
	}
}

// ResolveEvent 按规则 1-5 与中途换账号规则确定事件账号及可信度。
func (r *Resolver) ResolveEvent(raw collect.RawEvent) (string, model.Confidence) {
	// 源记录自带明确账号（如 Codex API 模式 session_meta）。
	if raw.AccountHint != nil && raw.AccountHint.Key != "" {
		return raw.AccountHint.Key, model.ConfidenceExact
	}

	client := raw.Event.Client
	follows := r.followsSwitch[client]
	eventTS := raw.Event.TS
	matchTS := eventTS
	if !follows && raw.SessionStart > 0 {
		matchTS = raw.SessionStart
	}

	// 规则 1：同会话的 statusLine 观测。
	// 按事件时间取之前最近一次；没有则取之后第一次，且其间该客户端无切换。
	if raw.SessionID != "" {
		if key, ok := r.resolveBySession(client, raw.SessionID, eventTS, follows); ok {
			return key, model.ConfidenceExact
		}
	}

	// 规则 2（轮询账号时间线）与规则 3（客户端切换日志）。
	if key, decided := r.resolveByTimeline(client, matchTS); decided {
		if key != "" {
			return key, model.ConfidenceInferred
		}
		// 处于明确未知区间（agent 停止期切换且无切换日志）或明确登出，不降级到规则 4，直接走规则 5。
		return r.resolveManualOrUnknown(client, eventTS)
	}

	// 规则 4：安装之后，该主机的该客户端只出现过一个账号（不适用于安装前的历史）。
	if r.installedAt > 0 && matchTS >= r.installedAt {
		if single, ok := r.postInstallSingle[client]; ok && single != "" {
			return single, model.ConfidenceInferred
		}
	}

	// 规则 5：manual 或 unknown。
	return r.resolveManualOrUnknown(client, eventTS)
}

// ResolveObservation 判定配额观测的归属：
// 自带账号照常使用；不跟随切换的客户端（如 Codex）无自带账号且来自切换前已开始会话的观测在切换后一律丢弃；
// 跟随切换的客户端（如 Claude Code）切换后旧会话立即使用新账号，观测按观测时刻归属新账号而不丢弃。
func (r *Resolver) ResolveObservation(raw collect.RawObservation) (string, ObsDecision) {
	if raw.Account != nil && raw.Account.Key != "" {
		return raw.Account.Key, ObsResolved
	}

	client := raw.Obs.Client
	obsTS := raw.Obs.ObservedAt

	if !r.followsSwitch[client] {
		if raw.SessionStart > 0 {
			if r.hasSwitchInOpenClosed(client, raw.SessionStart, obsTS) {
				return "", ObsDiscard
			}
		} else {
			// 会话开始时间未知时，若此前已发生过切换，无法排除其来自旧会话，保守丢弃。
			if r.hasAnySwitchAtOrBefore(client, obsTS) {
				return "", ObsDiscard
			}
		}
	}

	key, _ := r.ResolveEvent(collect.RawEvent{
		Event: model.Event{
			Client: client,
			TS:     obsTS,
		},
		SessionID:    raw.SessionID,
		SessionStart: raw.SessionStart,
	})
	if key != "" {
		return key, ObsResolved
	}
	return "", ObsUnknown
}

// CanUpgrade 判定新归属是否可以替换旧归属。
// 只允许 unknown -> manual -> inferred -> exact 严格提升；不会降级为 unknown。
func CanUpgrade(oldKey string, oldConf model.Confidence, newKey string, newConf model.Confidence) bool {
	if newKey == "" {
		return false
	}
	if oldKey == "" {
		return true
	}
	return newConf.Rank() > oldConf.Rank()
}

// PlanPollUpdate 根据上次活跃时间、上次账号、本次账号与停机期间的切换日志，
// 计算需要追加到账号时间线的条目（实现 collectors.md“agent 停止期间”判定）。
func PlanPollUpdate(
	client model.Client,
	lastActiveAt, now int64,
	downtimeThreshold int64,
	prevKey string,
	hasPrev bool,
	curr *model.Account,
	switchesInGap []collect.AccountSwitch,
) []TimelineEntry {
	return planTimelineUpdate(client, lastActiveAt, now, downtimeThreshold, prevKey, hasPrev, curr, switchesInGap, SourcePoll)
}

// PlanPluginUpdate 根据上次插件观测时间、上次账号与本次插件观测到的账号，
// 计算需要追加到账号时间线的条目（与 PlanPollUpdate 同等地位，使用 SourcePlugin）。
func PlanPluginUpdate(
	client model.Client,
	lastObservedAt, observedAt int64,
	downtimeThreshold int64,
	prevKey string,
	hasPrev bool,
	curr *model.Account,
) []TimelineEntry {
	return planTimelineUpdate(client, lastObservedAt, observedAt, downtimeThreshold, prevKey, hasPrev, curr, nil, SourcePlugin)
}

func planTimelineUpdate(
	client model.Client,
	lastActiveAt, now int64,
	downtimeThreshold int64,
	prevKey string,
	hasPrev bool,
	curr *model.Account,
	switchesInGap []collect.AccountSwitch,
	source TimelineSource,
) []TimelineEntry {
	currKey := ""
	if curr != nil {
		currKey = curr.Key
	}

	if !hasPrev {
		if currKey == "" {
			return nil
		}
		return []TimelineEntry{{
			Client:     client,
			At:         now,
			AccountKey: currKey,
			Source:     source,
		}}
	}

	// 前后账号相同：无论是否停机，均视为未切换。
	if currKey == prevKey {
		return nil
	}

	isDowntime := lastActiveAt > 0 && (now-lastActiveAt) > downtimeThreshold
	if !isDowntime {
		return []TimelineEntry{{
			Client:     client,
			At:         now,
			AccountKey: currKey,
			Source:     source,
		}}
	}

	// agent 停止期间账号发生变化：先用切换日志确定时刻，没有日志则把这段记为 unknown。
	var valid []collect.AccountSwitch
	for _, sw := range switchesInGap {
		if sw.At > lastActiveAt && sw.At <= now {
			valid = append(valid, sw)
		}
	}
	sort.SliceStable(valid, func(i, j int) bool { return valid[i].At < valid[j].At })

	if len(valid) > 0 {
		out := make([]TimelineEntry, 0, len(valid)+2)
		var lastLogKey string
		var lastLogAt int64
		for _, sw := range valid {
			k := ""
			if sw.Account != nil {
				k = sw.Account.Key
			}
			out = append(out, TimelineEntry{
				Client:     client,
				At:         sw.At,
				AccountKey: k,
				Source:     SourceSwitchLog,
			})
			lastLogKey = k
			lastLogAt = sw.At
		}
		if lastLogKey != currKey {
			gapAt := lastLogAt + 1
			if gapAt >= now {
				gapAt = now - 1
			}
			if gapAt > lastLogAt {
				out = append(out, TimelineEntry{
					Client:     client,
					At:         gapAt,
					AccountKey: "",
					Source:     SourceGap,
				})
			}
			out = append(out, TimelineEntry{
				Client:     client,
				At:         now,
				AccountKey: currKey,
				Source:     source,
			})
		}
		return out
	}

	gapAt := lastActiveAt + 1
	if gapAt >= now {
		gapAt = lastActiveAt
	}
	return []TimelineEntry{
		{
			Client:     client,
			At:         gapAt,
			AccountKey: "",
			Source:     SourceGap,
		},
		{
			Client:     client,
			At:         now,
			AccountKey: currKey,
			Source:     source,
		},
	}
}

func (r *Resolver) resolveBySession(client model.Client, sessionID string, eventTS int64, follows bool) (string, bool) {
	obs := r.sessionAccounts[sessionKey{client: client, sessionID: sessionID}]
	if len(obs) == 0 {
		return "", false
	}
	// 找到第一个 At > eventTS 的下标。
	idx := sort.Search(len(obs), func(i int) bool { return obs[i].At > eventTS })

	// 1a. 事件时间之前最近一次。
	if idx > 0 {
		prior := obs[idx-1]
		// 若客户端跟随切换，且在 prior.At 与 eventTS 之间发生了切换，则旧的 statusLine 已过期。
		if !follows || !r.hasSwitchInOpenClosed(client, prior.At, eventTS) {
			return prior.Account.Key, true
		}
	}

	// 1b. 没有可用的先前观测时，取之后第一次，且其间该客户端无切换。
	if idx < len(obs) {
		next := obs[idx]
		if !r.hasSwitchInOpenClosed(client, eventTS, next.At) {
			return next.Account.Key, true
		}
	}
	return "", false
}

// resolveByTimeline 合并判定规则 2（轮询时间线）与规则 3（切换日志）。
// decided=true 表示时间线给出了明确结论（可能为有效账号，也可能为明确未知缺口/登出）；
// decided=false 表示时间线在 matchTS 及之前尚无记录，应继续尝试规则 4 与 5。
func (r *Resolver) resolveByTimeline(client model.Client, matchTS int64) (string, bool) {
	poll, hasPoll := latestAtOrBefore(r.pollAndGap[client], matchTS)
	sw, hasSw := latestAtOrBefore(r.switchLogs[client], matchTS)

	if hasPoll {
		if poll.Source == SourceGap {
			// 停机未知区间内，仅当切换日志在该缺口开始之后记录了切换才可解析。
			if hasSw && sw.At >= poll.At {
				return sw.AccountKey, true
			}
			return "", true
		}
		// 若切换日志比上次轮询更新，以切换日志为准。
		if hasSw && sw.At > poll.At {
			return sw.AccountKey, true
		}
		return poll.AccountKey, true
	}

	if hasSw {
		return sw.AccountKey, true
	}
	return "", false
}

func (r *Resolver) resolveManualOrUnknown(client model.Client, eventTS int64) (string, model.Confidence) {
	rules := r.manualRules[client]
	for i := len(rules) - 1; i >= 0; i-- {
		mr := rules[i]
		// 与服务端 account_assignments 保持同一半开区间口径 [valid_from, valid_to)。
		if eventTS >= mr.FromTS && eventTS < mr.ToTS {
			return mr.AccountKey, model.ConfidenceManual
		}
	}
	return "", model.ConfidenceUnknown
}

func (r *Resolver) hasSwitchInOpenClosed(client model.Client, afterTS, upToTS int64) bool {
	if upToTS <= afterTS {
		return false
	}
	moments := r.switchMoments[client]
	idx := sort.Search(len(moments), func(i int) bool { return moments[i] > afterTS })
	return idx < len(moments) && moments[idx] <= upToTS
}

func (r *Resolver) hasAnySwitchAtOrBefore(client model.Client, upToTS int64) bool {
	moments := r.switchMoments[client]
	return len(moments) > 0 && moments[0] <= upToTS
}

func latestAtOrBefore(entries []TimelineEntry, ts int64) (TimelineEntry, bool) {
	if len(entries) == 0 {
		return TimelineEntry{}, false
	}
	idx := sort.Search(len(entries), func(i int) bool { return entries[i].At > ts })
	if idx == 0 {
		return TimelineEntry{}, false
	}
	return entries[idx-1], true
}
