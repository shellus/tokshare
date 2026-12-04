import { ArrowRight, Lock, ShieldCheck } from 'lucide-react';

function SharedCycleIllustration() {
  return (
    <svg className="hp-viz-svg" viewBox="0 0 420 156" fill="none" aria-hidden="true">
      {/* Cycle window frame */}
      <rect
        x="16"
        y="16"
        width="388"
        height="124"
        rx="12"
        fill="var(--hp-stage-surface)"
        stroke="var(--border-subtle)"
      />

      {/* Cycle ruler labels */}
      <text
        x="34"
        y="40"
        fill="var(--text-muted)"
        fontSize="11"
        fontWeight="600"
        fontFamily="var(--font-mono)"
      >
        5h CYCLE
      </text>
      <text
        x="386"
        y="40"
        textAnchor="end"
        fill="var(--text-secondary)"
        fontSize="11"
        fontWeight="600"
        fontFamily="var(--font-mono)"
      >
        08:00 — 13:00
      </text>

      {/* Stacked cycle bar */}
      <rect x="34" y="54" width="352" height="22" rx="6" fill="var(--bg-subtle)" />
      <rect
        x="36"
        y="56"
        width="132"
        height="18"
        rx="4"
        fill="var(--member-0)"
        className="hp-pulse-bar"
      />
      <rect
        x="171"
        y="56"
        width="82"
        height="18"
        rx="4"
        fill="var(--member-1)"
        className="hp-pulse-bar hp-pulse-bar-delay"
      />
      <rect
        x="256"
        y="56"
        width="56"
        height="18"
        rx="4"
        fill="var(--accent)"
        className="hp-pulse-bar hp-pulse-bar-delay-2"
      />

      {/* Vertical calibration ticks */}
      <line x1="122" y1="54" x2="122" y2="76" stroke="var(--hp-stage-surface)" strokeOpacity="0.45" />
      <line x1="210" y1="54" x2="210" y2="76" stroke="var(--hp-stage-surface)" strokeOpacity="0.45" />
      <line x1="298" y1="54" x2="298" y2="76" stroke="var(--hp-stage-surface)" strokeOpacity="0.45" />

      {/* Three member pills below */}
      <g transform="translate(34, 92)">
        <rect width="108" height="32" rx="8" fill="var(--bg-inset)" stroke="var(--border-subtle)" />
        <rect x="10" y="11" width="10" height="10" rx="3" fill="var(--member-0)" />
        <text x="27" y="20" fill="var(--text-primary)" fontSize="12" fontWeight="600">
          阿杰
        </text>
        <text
          x="96"
          y="20"
          textAnchor="end"
          fill="var(--text-secondary)"
          fontSize="12"
          fontWeight="700"
          fontFamily="var(--font-mono)"
        >
          42%
        </text>
      </g>

      <g transform="translate(156, 92)">
        <rect width="108" height="32" rx="8" fill="var(--bg-inset)" stroke="var(--border-subtle)" />
        <rect x="10" y="11" width="10" height="10" rx="3" fill="var(--member-1)" />
        <text x="27" y="20" fill="var(--text-primary)" fontSize="12" fontWeight="600">
          小林
        </text>
        <text
          x="96"
          y="20"
          textAnchor="end"
          fill="var(--text-secondary)"
          fontSize="12"
          fontWeight="700"
          fontFamily="var(--font-mono)"
        >
          26%
        </text>
      </g>

      <g transform="translate(278, 92)">
        <rect width="108" height="32" rx="8" fill="var(--bg-inset)" stroke="var(--border-subtle)" />
        <rect x="10" y="11" width="10" height="10" rx="3" fill="var(--accent)" />
        <text x="27" y="20" fill="var(--text-primary)" fontSize="12" fontWeight="600">
          我
        </text>
        <text
          x="96"
          y="20"
          textAnchor="end"
          fill="var(--text-secondary)"
          fontSize="12"
          fontWeight="700"
          fontFamily="var(--font-mono)"
        >
          18%
        </text>
      </g>
    </svg>
  );
}

function MultiToolHubIllustration() {
  return (
    <svg className="hp-viz-svg" viewBox="0 0 420 156" fill="none" aria-hidden="true">
      {/* Left 3 tool/machine chips */}
      <g>
        <rect
          x="14"
          y="16"
          width="134"
          height="34"
          rx="9"
          fill="var(--hp-stage-surface)"
          stroke="var(--provider-anthropic-border)"
        />
        <circle cx="30" cy="33" r="4.5" fill="var(--provider-anthropic)" />
        <text x="43" y="37" fill="var(--text-primary)" fontSize="12" fontWeight="600">
          Claude Code
        </text>

        <rect
          x="14"
          y="61"
          width="134"
          height="34"
          rx="9"
          fill="var(--hp-stage-surface)"
          stroke="var(--provider-openai-border)"
        />
        <circle cx="30" cy="78" r="4.5" fill="var(--provider-openai)" />
        <text x="43" y="82" fill="var(--text-primary)" fontSize="12" fontWeight="600">
          Codex
        </text>

        <rect
          x="14"
          y="106"
          width="134"
          height="34"
          rx="9"
          fill="var(--hp-stage-surface)"
          stroke="var(--provider-google-border)"
        />
        <circle cx="30" cy="123" r="4.5" fill="var(--provider-google)" />
        <text x="43" y="127" fill="var(--text-primary)" fontSize="12" fontWeight="600">
          Antigravity
        </text>
      </g>

      {/* Converging animated flow conduits */}
      <path
        d="M148 33 C 190 33, 194 78, 232 78"
        stroke="var(--provider-anthropic)"
        strokeWidth="1.75"
        strokeOpacity="0.7"
        className="hp-flow-line"
      />
      <path
        d="M148 78 L 232 78"
        stroke="var(--provider-openai)"
        strokeWidth="1.75"
        strokeOpacity="0.8"
        className="hp-flow-line"
      />
      <path
        d="M148 123 C 190 123, 194 78, 232 78"
        stroke="var(--provider-google)"
        strokeWidth="1.75"
        strokeOpacity="0.7"
        className="hp-flow-line"
      />

      {/* Right unified USD dashboard readout */}
      <g>
        <rect
          x="232"
          y="20"
          width="174"
          height="116"
          rx="12"
          fill="var(--hp-stage-surface)"
          stroke="var(--accent-border)"
        />
        <text x="250" y="44" fill="var(--text-muted)" fontSize="11" fontWeight="600">
          本月折算用量
        </text>
        <text
          x="250"
          y="76"
          fill="var(--text-primary)"
          fontSize="26"
          fontWeight="700"
          fontFamily="var(--font-mono)"
        >
          $148.60
        </text>

        {/* Mini trend polyline */}
        <path
          d="M250 116 L272 108 L294 112 L316 96 L338 102 L360 88 L386 92"
          stroke="var(--accent)"
          strokeWidth="2.2"
          strokeLinecap="round"
          strokeLinejoin="round"
        />
        <circle cx="386" cy="92" r="3.5" fill="var(--accent)" className="hp-breathe-node" />
      </g>
    </svg>
  );
}

function SilentDaemonIllustration() {
  return (
    <svg className="hp-viz-svg" viewBox="0 0 420 156" fill="none" aria-hidden="true">
      {/* Top direct lane: Local Tool -> Official API (no proxy) */}
      <rect
        x="16"
        y="24"
        width="116"
        height="40"
        rx="10"
        fill="var(--hp-stage-surface)"
        stroke="var(--border-strong)"
      />
      <text x="74" y="48" textAnchor="middle" fill="var(--text-primary)" fontSize="12.5" fontWeight="600">
        本机编码工具
      </text>

      <rect
        x="288"
        y="24"
        width="116"
        height="40"
        rx="10"
        fill="var(--hp-stage-surface)"
        stroke="var(--border-strong)"
      />
      <text x="346" y="48" textAnchor="middle" fill="var(--text-primary)" fontSize="12.5" fontWeight="600">
        官方服务直连
      </text>

      {/* Direct unobstructed beam */}
      <line
        x1="132"
        y1="44"
        x2="282"
        y2="44"
        stroke="var(--status-online)"
        strokeWidth="2.2"
        className="hp-flow-line"
      />
      <path d="M276 39 L285 44 L276 49" stroke="var(--status-online)" strokeWidth="2" strokeLinecap="round" strokeLinejoin="round" />

      <rect x="167" y="13" width="86" height="20" rx="10" fill="var(--status-online-bg)" stroke="var(--status-online-border)" />
      <text x="210" y="26.5" textAnchor="middle" fill="var(--status-online)" fontSize="10.5" fontWeight="600">
        直连 · 非反代
      </text>

      {/* Bottom side-car read-only daemon */}
      <path
        d="M74 64 L74 114 L132 114"
        stroke="var(--accent)"
        strokeWidth="1.6"
        strokeDasharray="4 4"
      />
      <text x="84" y="92" fill="var(--text-muted)" fontSize="10.5" fontWeight="500">
        只读日志
      </text>

      <rect
        x="134"
        y="92"
        width="148"
        height="44"
        rx="10"
        fill="var(--accent-soft)"
        stroke="var(--accent-border)"
      />
      <circle cx="154" cy="114" r="4.5" fill="var(--accent)" className="hp-breathe-node" />
      <text x="166" y="111" fill="var(--accent-text)" fontSize="12" fontWeight="700">
        tokshare daemon
      </text>
      <text x="166" y="126" fill="var(--text-secondary)" fontSize="10.5">
        后台静默上报
      </text>

      <line
        x1="282"
        y1="114"
        x2="334"
        y2="114"
        stroke="var(--accent)"
        strokeWidth="1.75"
        className="hp-flow-line-slow"
      />
      <rect
        x="336"
        y="96"
        width="68"
        height="36"
        rx="9"
        fill="var(--hp-stage-surface)"
        stroke="var(--border-subtle)"
      />
      <text x="370" y="118" textAnchor="middle" fill="var(--text-secondary)" fontSize="12" fontWeight="600">
        看板
      </text>
    </svg>
  );
}

function PrivacyControlIllustration() {
  return (
    <div className="hp-privacy-stage" aria-hidden="true">
      {/* Local boundary */}
      <div className="hp-local-vault">
        <div className="hp-vault-head">
          <Lock size={13} />
          <span>仅留本机</span>
        </div>
        <div className="hp-vault-lines">
          <div className="hp-vault-line" style={{ width: '88%' }} />
          <div className="hp-vault-line" style={{ width: '64%' }} />
          <div className="hp-vault-line" style={{ width: '76%' }} />
        </div>
        <div className="hp-vault-tag">
          <ShieldCheck size={12} />
          <span>对话与代码不出本机</span>
        </div>
      </div>

      {/* Selective gate */}
      <div className="hp-gate-divider">
        <ArrowRight size={17} />
      </div>

      {/* Selective share toggles */}
      <div className="hp-share-toggles">
        <div className="hp-toggle-row">
          <span>Claude Max</span>
          <span className="hp-switch-pill is-on">
            <span className="hp-switch-knob" />
          </span>
        </div>
        <div className="hp-toggle-row">
          <span>Codex 车次</span>
          <span className="hp-switch-pill is-on">
            <span className="hp-switch-knob" />
          </span>
        </div>
        <div className="hp-toggle-row is-off">
          <span>私人账号</span>
          <span className="hp-switch-pill">
            <span className="hp-switch-knob" />
          </span>
        </div>
      </div>
    </div>
  );
}

const FEATURES = [
  {
    key: 'shared-billing',
    title: '共用一个订阅，账算得清',
    subtitle: '拼车、家庭组、同登账号，谁用多少按周期算明白',
    visual: <SharedCycleIllustration />,
  },
  {
    key: 'solo-worth',
    title: '一个人用，也值得装',
    subtitle: 'Claude Code、Codex、Antigravity，所有机器汇成一张看板，用量折成美元',
    visual: <MultiToolHubIllustration />,
  },
  {
    key: 'install-forget',
    title: '装上就忘了它',
    subtitle: '后台守护程序无感上报，不是反代，不违反厂商政策',
    visual: <SilentDaemonIllustration />,
  },
  {
    key: 'privacy-control',
    title: '分享什么，你说了算',
    subtitle: '自选账号、Agent、周期分享到车次；对话和代码从不离开你的电脑',
    visual: <PrivacyControlIllustration />,
  },
];

export function FeatureShowcase() {
  return (
    <section className="hp-section" aria-label="核心特性">
      <div className="hp-features-grid">
        {FEATURES.map((item) => (
          <article key={item.key} className="hp-feature-card">
            <div className="hp-card-stage">{item.visual}</div>
            <div className="hp-card-copy">
              <h2 className="hp-card-title">{item.title}</h2>
              <p className="hp-card-subtitle">{item.subtitle}</p>
            </div>
          </article>
        ))}
      </div>
    </section>
  );
}
