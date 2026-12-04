import { useEffect, useState } from 'react';
import { usePrefersReducedMotion } from './useInView';

interface DemoMember {
  id: string;
  name: string;
  pct: number;
  stroke: string;
  glow: string;
  dot: string;
}

interface DemoFrame {
  members: DemoMember[];
  activeIndex: number;
  remainingLabel: string;
}

/**
 * 纯前端合成演示序列，不请求任何 API。
 * 初始帧与 prefers-reduced-motion 固定帧：Claude Max 5h 周期 62%（阿杰 31% / 小林 18% / 我 13%）。
 */
const DEMO_FRAMES: DemoFrame[] = [
  {
    members: [
      { id: 'ajie', name: '阿杰', pct: 31, stroke: 'url(#hp-grad-blue)', glow: '#3b82f6', dot: '#60a5fa' },
      { id: 'xiaolin', name: '小林', pct: 18, stroke: 'url(#hp-grad-amber)', glow: '#f59e0b', dot: '#fbbf24' },
      { id: 'me', name: '我', pct: 13, stroke: 'url(#hp-grad-teal)', glow: '#14b8a6', dot: '#5eead4' },
    ],
    activeIndex: 2,
    remainingLabel: '2h 14m 后重置',
  },
  {
    members: [
      { id: 'ajie', name: '阿杰', pct: 32, stroke: 'url(#hp-grad-blue)', glow: '#3b82f6', dot: '#60a5fa' },
      { id: 'xiaolin', name: '小林', pct: 18, stroke: 'url(#hp-grad-amber)', glow: '#f59e0b', dot: '#fbbf24' },
      { id: 'me', name: '我', pct: 13, stroke: 'url(#hp-grad-teal)', glow: '#14b8a6', dot: '#5eead4' },
    ],
    activeIndex: 0,
    remainingLabel: '2h 13m 后重置',
  },
  {
    members: [
      { id: 'ajie', name: '阿杰', pct: 32, stroke: 'url(#hp-grad-blue)', glow: '#3b82f6', dot: '#60a5fa' },
      { id: 'xiaolin', name: '小林', pct: 19, stroke: 'url(#hp-grad-amber)', glow: '#f59e0b', dot: '#fbbf24' },
      { id: 'me', name: '我', pct: 13, stroke: 'url(#hp-grad-teal)', glow: '#14b8a6', dot: '#5eead4' },
    ],
    activeIndex: 1,
    remainingLabel: '2h 12m 后重置',
  },
  {
    members: [
      { id: 'ajie', name: '阿杰', pct: 32, stroke: 'url(#hp-grad-blue)', glow: '#3b82f6', dot: '#60a5fa' },
      { id: 'xiaolin', name: '小林', pct: 19, stroke: 'url(#hp-grad-amber)', glow: '#f59e0b', dot: '#fbbf24' },
      { id: 'me', name: '我', pct: 14, stroke: 'url(#hp-grad-teal)', glow: '#14b8a6', dot: '#5eead4' },
    ],
    activeIndex: 2,
    remainingLabel: '2h 11m 后重置',
  },
  {
    members: [
      { id: 'ajie', name: '阿杰', pct: 31, stroke: 'url(#hp-grad-blue)', glow: '#3b82f6', dot: '#60a5fa' },
      { id: 'xiaolin', name: '小林', pct: 19, stroke: 'url(#hp-grad-amber)', glow: '#f59e0b', dot: '#fbbf24' },
      { id: 'me', name: '我', pct: 13, stroke: 'url(#hp-grad-teal)', glow: '#14b8a6', dot: '#5eead4' },
    ],
    activeIndex: 1,
    remainingLabel: '2h 12m 后重置',
  },
];

const CX = 340;
const CY = 286;
const RADIUS = 232;
const START_DEG = 165;
const SWEEP_DEG = 210;
const GAP_DEG = 2.6;

function polar(cx: number, cy: number, r: number, deg: number) {
  const rad = (deg * Math.PI) / 180;
  return {
    x: cx + r * Math.cos(rad),
    y: cy + r * Math.sin(rad),
  };
}

function describeArc(cx: number, cy: number, r: number, startDeg: number, endDeg: number): string {
  const start = polar(cx, cy, r, startDeg);
  const end = polar(cx, cy, r, endDeg);
  const largeArc = endDeg - startDeg > 180 ? 1 : 0;
  return `M ${start.x.toFixed(2)} ${start.y.toFixed(2)} A ${r} ${r} 0 ${largeArc} 1 ${end.x.toFixed(2)} ${end.y.toFixed(2)}`;
}

function arcLength(r: number, spanDeg: number): number {
  return (2 * Math.PI * r * Math.max(0, spanDeg)) / 360;
}

const TRACK_PATH = describeArc(CX, CY, RADIUS, START_DEG, START_DEG + SWEEP_DEG);
const TICKS = [0, 25, 50, 75, 100];

export function LiveQuotaDemo() {
  const reduced = usePrefersReducedMotion();
  const [chargeStage, setChargeStage] = useState(() => (reduced ? 3 : 0));
  const [frameIndex, setFrameIndex] = useState(0);
  const [parallax, setParallax] = useState({ x: 0, y: 0 });

  // Sequential charge-in of the 3 member arcs on load
  useEffect(() => {
    if (reduced) {
      setChargeStage(3);
      return;
    }
    const t1 = window.setTimeout(() => setChargeStage(1), 60);
    const t2 = window.setTimeout(() => setChargeStage(2), 260);
    const t3 = window.setTimeout(() => setChargeStage(3), 460);
    return () => {
      window.clearTimeout(t1);
      window.clearTimeout(t2);
      window.clearTimeout(t3);
    };
  }, [reduced]);

  // Subtle live breathing after initial charge
  useEffect(() => {
    if (reduced) {
      setFrameIndex(0);
      return;
    }

    let timerId: number | undefined;
    const start = () => {
      if (timerId !== undefined) return;
      timerId = window.setInterval(() => {
        if (document.visibilityState === 'hidden') return;
        setFrameIndex((prev) => (prev + 1) % DEMO_FRAMES.length);
      }, 2800);
    };
    const stop = () => {
      if (timerId !== undefined) {
        window.clearInterval(timerId);
        timerId = undefined;
      }
    };
    const onVisibility = () => {
      if (document.visibilityState === 'hidden') stop();
      else start();
    };

    const bootDelay = window.setTimeout(start, 1600);
    document.addEventListener('visibilitychange', onVisibility);
    return () => {
      window.clearTimeout(bootDelay);
      stop();
      document.removeEventListener('visibilitychange', onVisibility);
    };
  }, [reduced]);

  // Subtle passive cursor parallax for floating client tags on desktop
  useEffect(() => {
    if (reduced || typeof window === 'undefined') return;
    const onMove = (e: PointerEvent) => {
      if (e.pointerType !== 'mouse') return;
      const nx = (e.clientX / window.innerWidth - 0.5) * 16;
      const ny = (e.clientY / window.innerHeight - 0.5) * 12;
      setParallax({ x: nx, y: ny });
    };
    const onLeave = () => setParallax({ x: 0, y: 0 });
    window.addEventListener('pointermove', onMove, { passive: true });
    window.addEventListener('pointerleave', onLeave, { passive: true });
    return () => {
      window.removeEventListener('pointermove', onMove);
      window.removeEventListener('pointerleave', onLeave);
    };
  }, [reduced]);

  const frame = DEMO_FRAMES[reduced ? 0 : frameIndex];
  const totalPct = frame.members.reduce((sum, m) => sum + m.pct, 0);

  // Build exact geometric arcs for the 3 member beams
  let cursorDeg = START_DEG;
  const segments = frame.members.map((member, idx) => {
    const rawSpan = (member.pct / 100) * SWEEP_DEG;
    const startDeg = cursorDeg + (idx === 0 ? 0 : GAP_DEG / 2);
    const endDeg = cursorDeg + rawSpan - (idx < frame.members.length - 1 ? GAP_DEG / 2 : 0);
    cursorDeg += rawSpan;
    const len = arcLength(RADIUS, endDeg - startDeg);
    const charged = reduced || chargeStage >= idx + 1;
    return {
      ...member,
      path: describeArc(CX, CY, RADIUS, startDeg, endDeg),
      len,
      charged,
      endPoint: polar(CX, CY, RADIUS, endDeg),
    };
  });

  const leadTip = segments[segments.length - 1].endPoint;

  return (
    <div className="hp-arc-stage" data-testid="live-quota-demo" aria-label="额度光环实时演示">
      {/* Floating client tags around the arc (desktop only, subtle drift + parallax) */}
      <div
        className="hp-float-pill hp-float-claude"
        style={reduced ? undefined : { marginLeft: `${parallax.x * 0.7}px`, marginTop: `${parallax.y * 0.7}px` }}
        aria-hidden="true"
      >
        <span className="hp-float-dot" style={{ background: '#fbbf24', boxShadow: '0 0 8px #f59e0b' }} />
        <span>Claude Code</span>
      </div>
      <div
        className="hp-float-pill hp-float-codex"
        style={reduced ? undefined : { marginRight: `${-parallax.x * 0.9}px`, marginTop: `${parallax.y * 0.5}px` }}
        aria-hidden="true"
      >
        <span className="hp-float-dot" style={{ background: '#34d399', boxShadow: '0 0 8px #10b981' }} />
        <span>Codex</span>
      </div>
      <div
        className="hp-float-pill hp-float-ag"
        style={reduced ? undefined : { marginRight: `${-parallax.x * 0.6}px`, marginBottom: `${-parallax.y * 0.8}px` }}
        aria-hidden="true"
      >
        <span className="hp-float-dot" style={{ background: '#60a5fa', boxShadow: '0 0 8px #3b82f6' }} />
        <span>Antigravity</span>
      </div>

      {/* Main Optical Arc */}
      <div className="hp-arc-core">
        <svg
          className="hp-arc-svg"
          viewBox="0 0 680 390"
          fill="none"
          role="img"
          aria-label={`Claude Max 5h 周期已用 ${totalPct}%：${frame.members
            .map((m) => `${m.name} ${m.pct}%`)
            .join('，')}`}
        >
          <defs>
            <linearGradient id="hp-grad-blue" x1="0%" y1="100%" x2="100%" y2="0%">
              <stop offset="0%" stopColor="#2563eb" />
              <stop offset="100%" stopColor="#60a5fa" />
            </linearGradient>
            <linearGradient id="hp-grad-amber" x1="0%" y1="0%" x2="100%" y2="0%">
              <stop offset="0%" stopColor="#d97706" />
              <stop offset="100%" stopColor="#fbbf24" />
            </linearGradient>
            <linearGradient id="hp-grad-teal" x1="0%" y1="0%" x2="100%" y2="100%">
              <stop offset="0%" stopColor="#14b8a6" />
              <stop offset="100%" stopColor="#5eead4" />
            </linearGradient>
            <filter
              id="hp-arc-bloom"
              filterUnits="userSpaceOnUse"
              x="-120"
              y="-120"
              width="920"
              height="630"
            >
              <feGaussianBlur stdDeviation="16" />
            </filter>
            <filter
              id="hp-arc-bloom-inner"
              filterUnits="userSpaceOnUse"
              x="-120"
              y="-120"
              width="920"
              height="630"
            >
              <feGaussianBlur stdDeviation="6" />
            </filter>
            <filter
              id="hp-tip-bloom"
              filterUnits="userSpaceOnUse"
              x="-120"
              y="-120"
              width="920"
              height="630"
            >
              <feGaussianBlur stdDeviation="10" />
            </filter>
          </defs>

          {/* Subtle optical inner dial ring */}
          <path
            d={describeArc(CX, CY, RADIUS - 26, START_DEG + 4, START_DEG + SWEEP_DEG - 4)}
            stroke="rgba(255, 255, 255, 0.05)"
            strokeWidth="1"
            strokeDasharray="2 7"
          />

          {/* Outer calibration ticks */}
          {TICKS.map((t) => {
            const deg = START_DEG + (t / 100) * SWEEP_DEG;
            const p1 = polar(CX, CY, RADIUS + 18, deg);
            const p2 = polar(CX, CY, RADIUS + 27, deg);
            const labelP = polar(CX, CY, RADIUS + 43, deg);
            return (
              <g key={t}>
                <line
                  x1={p1.x}
                  y1={p1.y}
                  x2={p2.x}
                  y2={p2.y}
                  stroke="rgba(255, 255, 255, 0.36)"
                  strokeWidth="1.5"
                  strokeLinecap="round"
                />
                <text
                  x={labelP.x}
                  y={labelP.y + 4}
                  textAnchor="middle"
                  fill="#a3b5ca"
                  fontSize="13"
                  fontWeight="600"
                  fontFamily="var(--hp-font-mono)"
                >
                  {t}%
                </text>
              </g>
            );
          })}

          {/* Unfilled base track */}
          <path
            d={TRACK_PATH}
            stroke="rgba(255, 255, 255, 0.075)"
            strokeWidth="12"
            strokeLinecap="round"
          />

          {/* Member light beams (two-stage userSpaceOnUse soft bloom + luminous core, zero rectangular clip) */}
          {segments.map((seg) => (
            <g key={seg.id}>
              <path
                d={seg.path}
                stroke={seg.glow}
                strokeWidth="30"
                strokeLinecap="round"
                strokeOpacity={seg.charged ? 0.32 : 0}
                strokeDasharray={seg.len}
                strokeDashoffset={seg.charged ? 0 : seg.len}
                filter="url(#hp-arc-bloom)"
                className="hp-arc-beam"
              />
              <path
                d={seg.path}
                stroke={seg.glow}
                strokeWidth="18"
                strokeLinecap="round"
                strokeOpacity={seg.charged ? 0.42 : 0}
                strokeDasharray={seg.len}
                strokeDashoffset={seg.charged ? 0 : seg.len}
                filter="url(#hp-arc-bloom-inner)"
                className="hp-arc-beam"
              />
              <path
                d={seg.path}
                stroke={seg.stroke}
                strokeWidth="12"
                strokeLinecap="round"
                strokeDasharray={seg.len}
                strokeDashoffset={seg.charged ? 0 : seg.len}
                className="hp-arc-beam"
              />
            </g>
          ))}

          {/* Luminous tip flare at the end of the active quota beam */}
          {(reduced || chargeStage >= 3) && (
            <g style={{ transformOrigin: `${leadTip.x}px ${leadTip.y}px` }} className="hp-arc-tip-glow">
              <circle cx={leadTip.x} cy={leadTip.y} r="14" fill="#5eead4" opacity="0.6" filter="url(#hp-tip-bloom)" />
              <circle cx={leadTip.x} cy={leadTip.y} r="5.5" fill="#ffffff" />
            </g>
          )}
        </svg>

        {/* Center Readout */}
        <div className="hp-arc-readout">
          <span className="hp-arc-cycle-tag">Claude Max · 5h 周期</span>
          <span className="hp-arc-pct" data-testid="demo-total-pct">
            {totalPct}%
          </span>
          <span className="hp-arc-reset">
            <span className="hp-live-beacon" aria-hidden="true" />
            <span>{frame.remainingLabel}</span>
          </span>
        </div>
      </div>

      {/* Floating Member Light Legend */}
      <div className="hp-arc-members">
        {frame.members.map((member, idx) => (
          <div
            key={member.id}
            className={`hp-arc-member${!reduced && idx === frame.activeIndex ? ' is-active' : ''}`}
          >
            <span
              className="hp-member-beam-dot"
              style={{
                backgroundColor: member.dot,
                boxShadow: `0 0 12px 1px ${member.glow}`,
              }}
            />
            <span className="hp-arc-member-name">{member.name}</span>
            <span className="hp-arc-member-val">{member.pct}%</span>
          </div>
        ))}
      </div>

      {/* Compact client strip for mobile (replaces floating pills cleanly) */}
      <div className="hp-mobile-clients" aria-hidden="true">
        <span className="hp-mobile-client-chip">
          <span className="hp-float-dot" style={{ background: '#fbbf24' }} />
          Claude Code
        </span>
        <span className="hp-mobile-client-chip">
          <span className="hp-float-dot" style={{ background: '#34d399' }} />
          Codex
        </span>
        <span className="hp-mobile-client-chip">
          <span className="hp-float-dot" style={{ background: '#60a5fa' }} />
          Antigravity
        </span>
      </div>
    </div>
  );
}
