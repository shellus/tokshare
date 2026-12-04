import { useInViewOnce } from './useInView';

/**
 * “上车”三步发光概念连线（不出现任何真实可复制的安装命令）。
 */
export function OnboardingDiagram() {
  const { ref, inView } = useInViewOnce<HTMLDivElement>(0.25);

  return (
    <section className="hp-onboard" aria-label="三步开始使用">
      <div className="hp-wrap">
        <div ref={ref} className={`hp-conduit-wrap${inView ? ' is-lit' : ''}`}>
          {/* Continuous glowing optical conduit connecting the 3 nodes */}
          <div className="hp-conduit-track" aria-hidden="true">
            <div className="hp-conduit-fill" />
          </div>

          <div className="hp-nodes-grid">
            {/* Node 1: One-click copy */}
            <div className="hp-node hp-node-1">
              <div className="hp-node-orb" aria-hidden="true">
                <span className="hp-node-num">01</span>
                <svg width="34" height="34" viewBox="0 0 34 34" fill="none">
                  <rect
                    x="11"
                    y="11"
                    width="15"
                    height="17"
                    rx="3"
                    stroke="#60a5fa"
                    strokeWidth="1.8"
                  />
                  <path
                    d="M8 23V9.5C8 7.843 9.343 6.5 11 6.5H21"
                    stroke="rgba(148,163,184,0.55)"
                    strokeWidth="1.8"
                    strokeLinecap="round"
                  />
                  <line x1="15" y1="17" x2="22" y2="17" stroke="#e2f2ff" strokeWidth="1.8" strokeLinecap="round" />
                  <line x1="15" y1="21.5" x2="20" y2="21.5" stroke="#60a5fa" strokeWidth="1.8" strokeLinecap="round" />
                </svg>
              </div>
              <div className="hp-node-body">
                <h3 className="hp-node-title">用户中心一键复制</h3>
                <div className="hp-abstract-bars" aria-hidden="true">
                  <span className="hp-abstract-bar is-accent" style={{ width: 24 }} />
                  <span className="hp-abstract-bar" style={{ width: 38 }} />
                  <span className="hp-abstract-bar" style={{ width: 16 }} />
                </div>
              </div>
            </div>

            {/* Node 2: Paste into terminal (abstract bars only, no real command) */}
            <div className="hp-node hp-node-2">
              <div className="hp-node-orb" aria-hidden="true">
                <span className="hp-node-num">02</span>
                <svg width="34" height="34" viewBox="0 0 34 34" fill="none">
                  <rect
                    x="5"
                    y="8"
                    width="24"
                    height="18"
                    rx="4"
                    stroke="#5eead4"
                    strokeWidth="1.8"
                  />
                  <path
                    d="M11 14.5L14.5 17.5L11 20.5"
                    stroke="#5eead4"
                    strokeWidth="1.9"
                    strokeLinecap="round"
                    strokeLinejoin="round"
                  />
                  <line x1="17.5" y1="20.5" x2="23" y2="20.5" stroke="#ffffff" strokeWidth="1.9" strokeLinecap="round" />
                </svg>
              </div>
              <div className="hp-node-body">
                <h3 className="hp-node-title">粘贴到终端</h3>
                <div className="hp-abstract-bars" aria-hidden="true">
                  <span className="hp-abstract-bar" style={{ width: 14 }} />
                  <span className="hp-abstract-bar is-accent" style={{ width: 42 }} />
                  <span className="hp-abstract-bar" style={{ width: 20 }} />
                </div>
              </div>
            </div>

            {/* Node 3: Dashboard lights up */}
            <div className="hp-node hp-node-3">
              <div className="hp-node-orb" aria-hidden="true">
                <span className="hp-node-num">03</span>
                <svg width="36" height="36" viewBox="0 0 36 36" fill="none">
                  <path
                    d="M7 24 A 11.5 11.5 0 0 1 18 11.5"
                    stroke="#60a5fa"
                    strokeWidth="2.6"
                    strokeLinecap="round"
                  />
                  <path
                    d="M19.8 11.7 A 11.5 11.5 0 0 1 26.8 16.5"
                    stroke="#fbbf24"
                    strokeWidth="2.6"
                    strokeLinecap="round"
                  />
                  <path
                    d="M27.8 18.4 A 11.5 11.5 0 0 1 29 24"
                    stroke="#5eead4"
                    strokeWidth="2.6"
                    strokeLinecap="round"
                  />
                  <circle cx="18" cy="23.5" r="2.6" fill="#ffffff" />
                </svg>
              </div>
              <div className="hp-node-body">
                <h3 className="hp-node-title">看板开始出数据</h3>
                <div className="hp-abstract-bars" aria-hidden="true">
                  <span className="hp-abstract-bar" style={{ width: 22, background: '#60a5fa' }} />
                  <span className="hp-abstract-bar" style={{ width: 16, background: '#fbbf24' }} />
                  <span className="hp-abstract-bar is-accent" style={{ width: 14 }} />
                </div>
              </div>
            </div>
          </div>
        </div>

        <div className="hp-os-strip" aria-label="支持平台">
          <span>Windows</span>
          <span className="hp-os-sep" aria-hidden="true" />
          <span>macOS</span>
          <span className="hp-os-sep" aria-hidden="true" />
          <span>Linux</span>
        </div>
      </div>
    </section>
  );
}
