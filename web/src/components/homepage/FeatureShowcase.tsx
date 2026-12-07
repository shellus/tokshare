import { useEffect, useState } from 'react';
import { useInViewOnce } from './useInView';

const RECEIPT_STRIPS = [
  {
    name: '阿杰',
    pct: '31%',
    usd: '$23.25',
    tokens: '14.2M tok',
    fillPct: 78,
    color: 'var(--hp-blue-bright)',
    className: 'strip-0',
  },
  {
    name: '小林',
    pct: '18%',
    usd: '$13.50',
    tokens: '8.1M tok',
    fillPct: 48,
    color: 'var(--hp-amber-bright)',
    className: 'strip-1',
  },
  {
    name: '我',
    pct: '13%',
    usd: '$9.75',
    tokens: '5.9M tok',
    fillPct: 34,
    color: 'var(--hp-teal-bright)',
    className: 'strip-2',
  },
];

function TornReceiptVisual() {
  const { ref, inView } = useInViewOnce<HTMLDivElement>(0.25);

  return (
    <div ref={ref} className={`hp-receipt-stage${inView ? ' is-torn' : ''}`} aria-hidden="true">
      <div className="hp-receipt-glow" />
      <div className="hp-receipt-head">
        <span className="hp-receipt-title">CLAUDE MAX · 5H CYCLE</span>
        <span className="hp-receipt-total">62% · $46.50</span>
      </div>
      <div className="hp-receipt-strips">
        {RECEIPT_STRIPS.map((s) => (
          <div key={s.name} className={`hp-receipt-strip ${s.className}`}>
            <div className="hp-strip-who">
              <span className="hp-strip-name">{s.name}</span>
              <span className="hp-strip-tok">{s.tokens}</span>
            </div>
            <div className="hp-strip-bar-wrap">
              <div className="hp-strip-bar">
                <div
                  className="hp-strip-bar-fill"
                  style={{ width: `${s.fillPct}%`, background: s.color }}
                />
              </div>
              <div className="hp-strip-dots" />
            </div>
            <div className="hp-strip-nums">
              <span className="hp-strip-pct">{s.pct}</span>
              <span className="hp-strip-usd">{s.usd}</span>
            </div>
          </div>
        ))}
      </div>
    </div>
  );
}

const TARGET_USD = 148.6;

const STAR_NODES = [
  { x: 64, y: 58, label: 'MacBook · Claude Code', color: '#fbbf24', align: 'start' as const, dx: 14, dy: -12 },
  { x: 38, y: 230, label: 'Workstation · Codex', color: '#34d399', align: 'start' as const, dx: 12, dy: -16 },
  { x: 82, y: 404, label: 'Dev Box · Antigravity', color: '#60a5fa', align: 'start' as const, dx: 14, dy: 24 },
  { x: 616, y: 74, label: 'Linux · Claude Code', color: '#fbbf24', align: 'end' as const, dx: -14, dy: -12 },
  { x: 598, y: 392, label: 'Studio · Codex', color: '#34d399', align: 'end' as const, dx: -14, dy: 24 },
];

function ConstellationUsdVisual() {
  const { ref, inView, reduced } = useInViewOnce<HTMLDivElement>(0.25);
  const [displayVal, setDisplayVal] = useState(() => (reduced ? TARGET_USD : 0));

  useEffect(() => {
    if (reduced) {
      setDisplayVal(TARGET_USD);
      return;
    }
    if (!inView) return;

    let raf = 0;
    const duration = 1200;
    const start = performance.now();
    const tick = (now: number) => {
      const t = Math.min(1, (now - start) / duration);
      const eased = 1 - Math.pow(1 - t, 3);
      setDisplayVal(TARGET_USD * eased);
      if (t < 1) {
        raf = window.requestAnimationFrame(tick);
      }
    };
    raf = window.requestAnimationFrame(tick);
    return () => window.cancelAnimationFrame(raf);
  }, [inView, reduced]);

  const cx = 340;
  const cy = 230;

  return (
    <div ref={ref} className="hp-constellation-stage" aria-hidden="true">
      <svg className="hp-constellation-svg" viewBox="0 0 680 460" fill="none">
        <defs>
          <radialGradient id="hp-star-halo" cx="50%" cy="50%" r="50%">
            <stop offset="0%" stopColor="rgba(20, 184, 166, 0.28)" />
            <stop offset="62%" stopColor="rgba(20, 184, 166, 0.08)" />
            <stop offset="100%" stopColor="rgba(20, 184, 166, 0)" />
          </radialGradient>
        </defs>

        <circle cx={cx} cy={cy} r="215" fill="url(#hp-star-halo)" />
        <circle
          cx={cx}
          cy={cy}
          r="176"
          stroke="rgba(255, 255, 255, 0.08)"
          strokeDasharray="3 9"
        />

        {STAR_NODES.map((node, i) => {
          const midX = (node.x + cx) / 2;
          const midY = (node.y + cy) / 2 + (i % 2 === 0 ? -20 : 20);
          const d = `M ${node.x} ${node.y} Q ${midX} ${midY} ${cx} ${cy}`;
          return (
            <g key={node.label}>
              <path d={d} stroke={node.color} strokeOpacity="0.26" strokeWidth="1.4" />
              <path
                d={d}
                stroke={node.color}
                strokeOpacity="0.88"
                strokeWidth="2"
                className="hp-star-ray"
              />
              {!reduced && (
                <circle r="3.2" fill={node.color} opacity="0">
                  <animateMotion dur="2.6s" begin={`${i * 0.45}s`} repeatCount="indefinite" path={d} />
                  <animate
                    attributeName="opacity"
                    dur="2.6s"
                    begin={`${i * 0.45}s`}
                    repeatCount="indefinite"
                    values="0;1;1;0"
                    keyTimes="0;0.12;0.8;1"
                  />
                </circle>
              )}
              <circle cx={node.x} cy={node.y} r="13" fill={node.color} fillOpacity="0.22" className="hp-star-pulse" />
              <circle cx={node.x} cy={node.y} r="5.5" fill={node.color} />
              <text
                x={node.x + node.dx}
                y={node.y + node.dy}
                textAnchor={node.align}
                fill="#cbd5e1"
                fontSize="13.5"
                fontWeight="500"
                fontFamily="var(--hp-font-mono)"
              >
                {node.label}
              </text>
            </g>
          );
        })}
      </svg>

      <div className="hp-usd-focal">
        <span className="hp-usd-eyebrow">30D EQUIVALENT</span>
        <span className="hp-usd-value">${displayVal.toFixed(2)}</span>
        <span className="hp-usd-caption">5 台主机 · 3 个客户端汇总</span>
      </div>
    </div>
  );
}

function PrivacySieveVisual() {
  return (
    <div className="hp-sieve-stage" aria-hidden="true">
      {/* Blurred unreadable local prompts & source code */}
      <div className="hp-local-blur-box">
        <span className="hp-local-label">LOCAL · 仅留本机</span>
        <div className="hp-redacted-block">
          <div className="hp-redacted-bar" style={{ width: '92%' }} />
          <div className="hp-redacted-bar" style={{ width: '68%' }} />
          <div className="hp-redacted-bar" style={{ width: '84%' }} />
          <div className="hp-redacted-bar" style={{ width: '54%' }} />
          <div className="hp-redacted-bar" style={{ width: '76%' }} />
        </div>
        <div className="hp-local-seal">对话与代码，绝不出本机</div>
      </div>

      {/* Luminous sieve passing only numeric tokens & percentages */}
      <div className="hp-sieve-lane">
        <div className="hp-sieve-wall" />
        <span className="hp-particle p1">1.4k</span>
        <span className="hp-particle p2">62%</span>
        <span className="hp-particle p3">5h</span>
        <span className="hp-particle p4">0.8%</span>
      </div>

      {/* Selective share switches to pools */}
      <div className="hp-switch-stack">
        <div className="hp-channel-switch is-on">
          <div className="hp-channel-info">
            <span className="hp-channel-name">Claude Max</span>
            <span className="hp-channel-dest">→ 周末拼车池</span>
          </div>
          <span className="hp-toggle-track is-on">
            <span className="hp-toggle-thumb" />
          </span>
        </div>

        <div className="hp-channel-switch is-on">
          <div className="hp-channel-info">
            <span className="hp-channel-name">Codex</span>
            <span className="hp-channel-dest">→ 工作室车次</span>
          </div>
          <span className="hp-toggle-track is-on">
            <span className="hp-toggle-thumb" />
          </span>
        </div>

        <div className="hp-channel-switch is-off">
          <div className="hp-channel-info">
            <span className="hp-channel-name">私人账号</span>
            <span className="hp-channel-dest">仅自己可见</span>
          </div>
          <span className="hp-toggle-track">
            <span className="hp-toggle-thumb" />
          </span>
        </div>
      </div>
    </div>
  );
}

export function FeatureShowcase() {
  return (
    <div className="hp-scenes" aria-label="核心特性">
      {/* ① 共用一个订阅，账算得清（文左图右） */}
      <section className="hp-scene">
        <div className="hp-wrap hp-scene-grid">
          <div className="hp-scene-copy">
            <span className="hp-scene-index">01</span>
            <h2 className="hp-scene-title">
              共用一个订阅，
              <br />
              账算得清
            </h2>
            <p className="hp-scene-subtitle">拼车、家庭组、同登账号，谁用多少按周期算明白</p>
          </div>
          <div className="hp-scene-visual hp-bleed-right">
            <TornReceiptVisual />
          </div>
        </div>
      </section>

      {/* ② 一个人用，也值得装（图左文右） */}
      <section className="hp-scene is-reversed">
        <div className="hp-wrap hp-scene-grid">
          <div className="hp-scene-visual hp-bleed-left">
            <ConstellationUsdVisual />
          </div>
          <div className="hp-scene-copy">
            <span className="hp-scene-index">02</span>
            <h2 className="hp-scene-title">
              一个人用，
              <br />
              也值得装
            </h2>
            <p className="hp-scene-subtitle">
              Claude Code、Codex、Antigravity，所有机器汇成一张看板，用量折成美元
            </p>
          </div>
        </div>
      </section>

      {/* ③ 装上就忘了它（居中极简大留白 —— 全页休止符） */}
      <section className="hp-scene hp-scene-quiet">
        <div className="hp-wrap hp-quiet-inner">
          <span className="hp-scene-index">03</span>

          <div className="hp-daemon-orb-wrap" aria-hidden="true">
            <span className="hp-daemon-ring" />
            <span className="hp-daemon-ring hp-daemon-ring-2" />
            <span className="hp-daemon-halo" />
            <span className="hp-daemon-core" />
          </div>

          <h2 className="hp-scene-title">装上就忘了它</h2>
          <p className="hp-scene-subtitle">后台守护程序无感上报，不是反代，不违反厂商政策</p>

          <div className="hp-quiet-paths" aria-hidden="true">
            <div className="hp-path-row hp-path-crossed">
              <span>本机工具</span>
              <span className="hp-strike-line" />
              <span className="hp-crossed-word">反代转发</span>
            </div>
            <div className="hp-path-row hp-path-direct">
              <span>本机工具</span>
              <span className="hp-direct-track">
                <span className="hp-direct-beam" />
                <span className="hp-direct-arrow" />
              </span>
              <span>官方直连</span>
            </div>
          </div>
        </div>
      </section>

      {/* ④ 分享什么，你说了算（文左图右） */}
      <section className="hp-scene">
        <div className="hp-wrap hp-scene-grid">
          <div className="hp-scene-copy">
            <span className="hp-scene-index">04</span>
            <h2 className="hp-scene-title">
              分享什么，
              <br />
              你说了算
            </h2>
            <p className="hp-scene-subtitle">
              自选账号、Agent、周期分享到车次；对话和代码从不离开你的电脑
            </p>
          </div>
          <div className="hp-scene-visual hp-bleed-right">
            <PrivacySieveVisual />
          </div>
        </div>
      </section>
    </div>
  );
}
