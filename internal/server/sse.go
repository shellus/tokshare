package server

import (
	"sync"
)

// SSEEvent 是推送给网页的轻量变更通知（不含明细数据）。
type SSEEvent struct {
	Scope  string `json:"scope"`  // "user" / "pool"
	ID     string `json:"id"`     // user_id / pool_id
	Reason string `json:"reason"` // ingest / share / member / assignment / pool / quota_group
	TS     int64  `json:"ts"`
}

// SSEBroker 按主题（user:<id> / pool:<id>）管理 SSE 订阅者。
type SSEBroker struct {
	mu   sync.RWMutex
	subs map[string]map[chan SSEEvent]struct{}
}

func NewSSEBroker() *SSEBroker {
	return &SSEBroker{
		subs: make(map[string]map[chan SSEEvent]struct{}),
	}
}

func topicKey(scope, id string) string {
	return scope + ":" + id
}

func (b *SSEBroker) Subscribe(scope, id string) (<-chan SSEEvent, func()) {
	key := topicKey(scope, id)
	ch := make(chan SSEEvent, 16)
	b.mu.Lock()
	if b.subs[key] == nil {
		b.subs[key] = make(map[chan SSEEvent]struct{})
	}
	b.subs[key][ch] = struct{}{}
	b.mu.Unlock()

	cancel := func() {
		b.mu.Lock()
		if m := b.subs[key]; m != nil {
			delete(m, ch)
			if len(m) == 0 {
				delete(b.subs, key)
			}
		}
		b.mu.Unlock()
	}
	return ch, cancel
}

func (b *SSEBroker) Publish(ev SSEEvent) {
	key := topicKey(ev.Scope, ev.ID)
	b.mu.RLock()
	m := b.subs[key]
	if len(m) == 0 {
		b.mu.RUnlock()
		return
	}
	targets := make([]chan SSEEvent, 0, len(m))
	for ch := range m {
		targets = append(targets, ch)
	}
	b.mu.RUnlock()

	for _, ch := range targets {
		select {
		case ch <- ev:
		default:
			// 订阅者缓冲已满时丢弃冗余通知（网页只需收到“有变化”即可）。
		}
	}
}
