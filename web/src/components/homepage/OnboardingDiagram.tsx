import { ArrowRight, Check, Copy, Laptop, Monitor, Terminal } from 'lucide-react';

/**
 * “上车”三步概念示意图（非操作说明，不出现真实可复制的安装命令）。
 */
export function OnboardingDiagram() {
  return (
    <section className="hp-section" aria-label="三步开始使用">
      <div className="hp-onboard-wrap">
        <div className="hp-onboard-grid">
          {/* Step 1: One-click copy from user center */}
          <div className="hp-step-card">
            <div className="hp-step-visual" aria-hidden="true">
              <div className="hp-copy-mock">
                <div className="hp-copy-bars">
                  <div className="hp-copy-bar" style={{ width: '92%' }} />
                  <div className="hp-copy-bar" style={{ width: '64%' }} />
                </div>
                <span className="hp-copy-pill">
                  <Copy size={12} />
                  <span>复制</span>
                </span>
              </div>
            </div>
            <div className="hp-step-meta">
              <span className="hp-step-num">1</span>
              <span className="hp-step-label">用户中心一键复制</span>
            </div>
          </div>

          <div className="hp-step-arrow" aria-hidden="true">
            <ArrowRight size={20} />
          </div>

          {/* Step 2: Paste into terminal (abstract placeholder bars, no real command) */}
          <div className="hp-step-card">
            <div className="hp-step-visual is-terminal" aria-hidden="true">
              <div className="hp-term-chrome">
                <span className="hp-term-dot" />
                <span className="hp-term-dot" />
                <span className="hp-term-dot" />
              </div>
              <div className="hp-term-body">
                <div className="hp-term-row">
                  <span className="hp-term-prompt">&gt;</span>
                  <span className="hp-term-skeleton accent" style={{ width: '26%' }} />
                  <span className="hp-term-skeleton" style={{ width: '38%' }} />
                  <span className="hp-term-skeleton" style={{ width: '16%' }} />
                  <span className="hp-term-caret" />
                </div>
                <div className="hp-term-ok">
                  <Check size={12} />
                  <span>后台守护已就绪</span>
                </div>
              </div>
            </div>
            <div className="hp-step-meta">
              <span className="hp-step-num">2</span>
              <span className="hp-step-label">粘贴到终端</span>
            </div>
          </div>

          <div className="hp-step-arrow" aria-hidden="true">
            <ArrowRight size={20} />
          </div>

          {/* Step 3: Dashboard comes alive */}
          <div className="hp-step-card">
            <div className="hp-step-visual" aria-hidden="true">
              <div className="hp-dash-mock">
                <div className="hp-dash-mock-head">
                  <span>实时周期</span>
                  <span className="mono" style={{ color: 'var(--status-online)', fontWeight: 600 }}>
                    ● 在线
                  </span>
                </div>
                <div className="hp-dash-mock-bars">
                  <div style={{ width: '36%', background: 'var(--member-0)', borderRadius: 2 }} />
                  <div style={{ width: '24%', background: 'var(--member-1)', borderRadius: 2 }} />
                  <div style={{ width: '16%', background: 'var(--accent)', borderRadius: 2 }} />
                </div>
                <div className="hp-dash-mock-spark">
                  <div className="hp-spark-col" style={{ height: '42%' }} />
                  <div className="hp-spark-col" style={{ height: '66%' }} />
                  <div className="hp-spark-col" style={{ height: '54%' }} />
                  <div className="hp-spark-col" style={{ height: '84%' }} />
                  <div className="hp-spark-col" style={{ height: '72%' }} />
                  <div className="hp-spark-col" style={{ height: '96%' }} />
                </div>
              </div>
            </div>
            <div className="hp-step-meta">
              <span className="hp-step-num">3</span>
              <span className="hp-step-label">看板开始出数据</span>
            </div>
          </div>
        </div>

        {/* Supported OS pills */}
        <div className="hp-platforms" aria-label="支持平台">
          <span className="hp-platform-pill">
            <Monitor size={14} />
            <span>Windows</span>
          </span>
          <span className="hp-platform-pill">
            <Laptop size={14} />
            <span>macOS</span>
          </span>
          <span className="hp-platform-pill">
            <Terminal size={14} />
            <span>Linux</span>
          </span>
        </div>
      </div>
    </section>
  );
}
