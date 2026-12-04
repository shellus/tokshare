import { useEffect, useState } from 'react';

interface DemoMember {
  id: string;
  name: string;
  pct: number;
  color: string;
}

interface DemoFrame {
  members: DemoMember[];
  activeIndex: number;
  codexPct: number;
  antigravityPct: number;
  remainingLabel: string;
}

/**
 * 纯前端合成演示序列，不请求任何 API。
 * 第 0 帧即静态首帧（以及 prefers-reduced-motion 下的固定帧）：
 * Claude Max 5h 周期 62%（阿杰 31% / 小林 18% / 我 13%）。
 */
const DEMO_FRAMES: DemoFrame[] = [
  {
    members: [
      { id: 'ajie', name: '阿杰', pct: 31, color: 'var(--member-0)' },
      { id: 'xiaolin', name: '小林', pct: 18, color: 'var(--member-1)' },
      { id: 'me', name: '我', pct: 13, color: 'var(--accent)' },
    ],
    activeIndex: 0,
    codexPct: 41,
    antigravityPct: 28,
    remainingLabel: '2h 14m 后重置',
  },
  {
    members: [
      { id: 'ajie', name: '阿杰', pct: 32, color: 'var(--member-0)' },
      { id: 'xiaolin', name: '小林', pct: 18, color: 'var(--member-1)' },
      { id: 'me', name: '我', pct: 13, color: 'var(--accent)' },
    ],
    activeIndex: 0,
    codexPct: 42,
    antigravityPct: 28,
    remainingLabel: '2h 13m 后重置',
  },
  {
    members: [
      { id: 'ajie', name: '阿杰', pct: 32, color: 'var(--member-0)' },
      { id: 'xiaolin', name: '小林', pct: 19, color: 'var(--member-1)' },
      { id: 'me', name: '我', pct: 13, color: 'var(--accent)' },
    ],
    activeIndex: 1,
    codexPct: 42,
    antigravityPct: 29,
    remainingLabel: '2h 12m 后重置',
  },
  {
    members: [
      { id: 'ajie', name: '阿杰', pct: 32, color: 'var(--member-0)' },
      { id: 'xiaolin', name: '小林', pct: 19, color: 'var(--member-1)' },
      { id: 'me', name: '我', pct: 14, color: 'var(--accent)' },
    ],
    activeIndex: 2,
    codexPct: 43,
    antigravityPct: 30,
    remainingLabel: '2h 11m 后重置',
  },
  {
    members: [
      { id: 'ajie', name: '阿杰', pct: 31, color: 'var(--member-0)' },
      { id: 'xiaolin', name: '小林', pct: 19, color: 'var(--member-1)' },
      { id: 'me', name: '我', pct: 13, color: 'var(--accent)' },
    ],
    activeIndex: 1,
    codexPct: 42,
    antigravityPct: 29,
    remainingLabel: '2h 12m 后重置',
  },
];

function prefersReducedMotion(): boolean {
  if (typeof window === 'undefined' || typeof window.matchMedia !== 'function') {
    return false;
  }
  return window.matchMedia('(prefers-reduced-motion: reduce)').matches;
}

export function LiveQuotaDemo() {
  const [frameIndex, setFrameIndex] = useState(0);
  const [reduced, setReduced] = useState(prefersReducedMotion);

  useEffect(() => {
    if (typeof window === 'undefined' || typeof window.matchMedia !== 'function') return;
    const mq = window.matchMedia('(prefers-reduced-motion: reduce)');
    const onChange = () => {
      setReduced(mq.matches);
      if (mq.matches) {
        setFrameIndex(0);
      }
    };
    mq.addEventListener?.('change', onChange);
    return () => mq.removeEventListener?.('change', onChange);
  }, []);

  useEffect(() => {
    if (reduced) return;

    let timerId: number | undefined;
    const start = () => {
      if (timerId !== undefined) return;
      timerId = window.setInterval(() => {
        if (document.visibilityState === 'hidden') return;
        setFrameIndex((prev) => (prev + 1) % DEMO_FRAMES.length);
      }, 2600);
    };
    const stop = () => {
      if (timerId !== undefined) {
        window.clearInterval(timerId);
        timerId = undefined;
      }
    };
    const onVisibility = () => {
      if (document.visibilityState === 'hidden') {
        stop();
      } else {
        start();
      }
    };

    start();
    document.addEventListener('visibilitychange', onVisibility);
    return () => {
      stop();
      document.removeEventListener('visibilitychange', onVisibility);
    };
  }, [reduced]);

  const frame = DEMO_FRAMES[reduced ? 0 : frameIndex];
  const totalPct = frame.members.reduce((sum, m) => sum + m.pct, 0);
  const remainingPct = Math.max(0, 100 - totalPct);

  return (
    <div className="hp-demo-wrap" aria-label="额度看板实时演示">
      <div className="hp-demo-card" data-testid="live-quota-demo">
        {/* Top bar */}
        <div className="hp-demo-header">
          <div className="hp-demo-plan">
            <span className="hp-demo-plan-name">Claude Max</span>
            <span className="hp-demo-cycle-badge">5h 周期</span>
          </div>
          <div className="hp-demo-live-meta">
            <span className="mono">{frame.remainingLabel}</span>
            <span className="hp-live-dot-wrap" aria-hidden="true">
              <span className="hp-live-ring" />
              <span className="hp-live-dot" />
            </span>
          </div>
        </div>

        {/* Headline Percentage */}
        <div className="hp-demo-readout">
          <div className="hp-demo-pct-group">
            <span className="hp-demo-pct" data-testid="demo-total-pct">
              {totalPct}%
            </span>
            <span className="hp-demo-pct-unit">本周期已用</span>
          </div>
          <span className="hp-demo-remaining">剩余 {remainingPct}%</span>
        </div>

        {/* Segmented Calibrated Bar */}
        <div className="hp-meter-shell">
          <div
            className="hp-meter-track"
            role="img"
            aria-label={`Claude Max 5h 周期已用 ${totalPct}%：${frame.members
              .map((m) => `${m.name} ${m.pct}%`)
              .join('，')}`}
          >
            {frame.members.map((member, idx) => (
              <div
                key={member.id}
                className={`hp-meter-seg${!reduced && idx === frame.activeIndex ? ' is-active' : ''}`}
                style={{
                  width: `${member.pct}%`,
                  backgroundColor: member.color,
                }}
              />
            ))}
          </div>
          <div className="hp-meter-ticks" aria-hidden="true">
            <span>0%</span>
            <span>25%</span>
            <span>50%</span>
            <span>75%</span>
            <span>100%</span>
          </div>
        </div>

        {/* Member Share Rows */}
        <div className="hp-demo-members">
          {frame.members.map((member, idx) => (
            <div
              key={member.id}
              className={`hp-demo-member-row${!reduced && idx === frame.activeIndex ? ' is-active' : ''}`}
            >
              <div className="hp-member-id">
                <span className="hp-member-dot" style={{ backgroundColor: member.color }} />
                <span className="hp-member-name">{member.name}</span>
              </div>
              <div className="hp-member-bar-bg" aria-hidden="true">
                <div
                  className="hp-member-bar-fill"
                  style={{
                    width: `${Math.min(100, (member.pct / 50) * 100)}%`,
                    backgroundColor: member.color,
                  }}
                />
              </div>
              <span className="hp-member-pct">{member.pct}%</span>
            </div>
          ))}
        </div>

        {/* Secondary Multi-Tool Preview */}
        <div className="hp-demo-secondary" aria-hidden="true">
          <div className="hp-mini-cycle">
            <div className="hp-mini-cycle-head">
              <span className="hp-mini-cycle-label">Codex · 7d</span>
              <span className="hp-mini-cycle-pct">{frame.codexPct}%</span>
            </div>
            <div className="hp-mini-track">
              <div
                className="hp-mini-seg"
                style={{ width: `${Math.round(frame.codexPct * 0.56)}%`, background: 'var(--provider-openai)' }}
              />
              <div
                className="hp-mini-seg"
                style={{ width: `${Math.round(frame.codexPct * 0.44)}%`, background: 'var(--member-3)' }}
              />
            </div>
          </div>

          <div className="hp-mini-cycle">
            <div className="hp-mini-cycle-head">
              <span className="hp-mini-cycle-label">Antigravity · 5h</span>
              <span className="hp-mini-cycle-pct">{frame.antigravityPct}%</span>
            </div>
            <div className="hp-mini-track">
              <div
                className="hp-mini-seg"
                style={{ width: `${Math.round(frame.antigravityPct * 0.62)}%`, background: 'var(--provider-google)' }}
              />
              <div
                className="hp-mini-seg"
                style={{ width: `${Math.round(frame.antigravityPct * 0.38)}%`, background: 'var(--member-2)' }}
              />
            </div>
          </div>
        </div>
      </div>
    </div>
  );
}
