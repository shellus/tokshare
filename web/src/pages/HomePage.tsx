import '@fontsource-variable/space-grotesk';
import '@fontsource-variable/jetbrains-mono';
import { Link } from 'react-router-dom';
import { ArrowRight } from 'lucide-react';
import { GitHubMark } from '../components/homepage/BrandIcons';
import { FeatureShowcase } from '../components/homepage/FeatureShowcase';
import { LiveQuotaDemo } from '../components/homepage/LiveQuotaDemo';
import { OnboardingDiagram } from '../components/homepage/OnboardingDiagram';
import { useSession } from '../context/SessionContext';
import { GITHUB_REPO_URL } from '../utils/installCmd';
import '../styles/homepage.css';

/**
 * 纯合成等宽代码纹理，用于开源横幅背景氛围（不含真实域名、路径或凭据）。
 */
const SYNTHETIC_CODE_LINES = `func ReadUsageStream(src io.Reader) ([]Event, error) {
    // read-only scan: prompts, titles and source code are never touched
    dec := json.NewDecoder(src)
    var out []Event
    for dec.More() {
        var row rawMetric
        if err := dec.Decode(&row); err != nil { continue }
        out = append(out, Event{
            TimestampMS: row.TimeUTC,
            Model:       row.ModelName,
            InputTok:    row.InputTokens,
            OutputTok:   row.OutputTokens,
        })
    }
    return out, nil
}
func RedactKey(raw string) string {
    sum := sha256.Sum256([]byte(raw))
    return raw[:4] + "-" + hex.EncodeToString(sum[:4])
}
func AllocateShares(window CycleWindow, obs []QuotaPoint) ShareReport {
    total := window.OfficialUsedFraction()
    return ComputeMemberRatios(total, obs, window.Members)
}
func OpenReadOnly(path string) (*sql.DB, error) {
    return sql.Open("sqlite", "file:"+path+"?mode=ro&_busy_timeout=1500")
}`;

const SYNTHETIC_CODE_TEXTURE = `${SYNTHETIC_CODE_LINES}\n${SYNTHETIC_CODE_LINES}`;

function EntryActions({ isLoggedIn }: { isLoggedIn: boolean }) {
  return (
    <div className="hp-cta-row">
      {isLoggedIn ? (
        <Link to="/me" className="hp-btn hp-btn-light">
          <span>进入控制台</span>
          <ArrowRight size={17} className="hp-btn-arrow" />
        </Link>
      ) : (
        <Link to="/login" className="hp-btn hp-btn-light">
          <span>开始使用</span>
          <ArrowRight size={17} className="hp-btn-arrow" />
        </Link>
      )}

      <a
        href={GITHUB_REPO_URL}
        target="_blank"
        rel="noopener noreferrer"
        className="hp-btn hp-btn-ghost"
      >
        <GitHubMark size={17} />
        <span>GitHub</span>
      </a>
    </div>
  );
}

export default function HomePage() {
  const { session } = useSession();
  const isLoggedIn = session?.type === 'user';

  return (
    <div className="hp-page">
      {/* Deep optical aurora + subtle cinema grain (pointer-events: none, no grid) */}
      <div className="hp-atmosphere" aria-hidden="true">
        <div className="hp-aurora hp-aurora-teal" />
        <div className="hp-aurora hp-aurora-blue" />
        <div className="hp-aurora hp-aurora-amber" />
      </div>
      <div className="hp-grain" aria-hidden="true" />

      {/* Minimal fixed-dark sticky topbar (no theme toggle on brand brochure) */}
      <header className="hp-topbar">
        <div className="hp-wrap hp-topbar-inner">
          <Link to="/" className="hp-nav-brand">
            <span className="hp-brand-prism" aria-hidden="true" />
            <span>tokshare</span>
          </Link>

          <div className="hp-topbar-right">
            <a
              href={GITHUB_REPO_URL}
              target="_blank"
              rel="noopener noreferrer"
              className="hp-topbar-link"
            >
              <GitHubMark size={16} />
              <span>GitHub</span>
            </a>

            <Link to={isLoggedIn ? '/me' : '/login'} className="hp-btn hp-btn-light hp-btn-sm">
              <span>{isLoggedIn ? '进入控制台' : '开始使用'}</span>
            </Link>
          </div>
        </div>
      </header>

      <main>
        {/* 1. Centered Hero Poster */}
        <section className="hp-hero" aria-label="产品概览">
          <div className="hp-wrap">
            <div className="hp-hero-head">
              <h1 className="hp-wordmark">tokshare</h1>
              <p className="hp-slogan">每一份 AI 额度，都看得见</p>
              <div className="hp-hero-actions">
                <EntryActions isLoggedIn={isLoggedIn} />
              </div>
            </div>

            <LiveQuotaDemo />
          </div>
        </section>

        {/* 2. Four Full-Width Z-Pattern Scenes */}
        <FeatureShowcase />

        {/* 3a. Full-Bleed Open-Source Banner with Drifting Code Texture */}
        <section className="hp-oss-band" aria-label="开源与自部署">
          <div className="hp-code-backdrop" aria-hidden="true">
            <div className="hp-code-scroll">{SYNTHETIC_CODE_TEXTURE}</div>
          </div>

          <div className="hp-wrap hp-oss-content">
            <div className="hp-oss-text">
              <h2 className="hp-oss-title">开源 · 可审计 · 可自己部署</h2>
              <p className="hp-oss-sub">客户端代码全部公开，想用自己的服务器也行</p>
            </div>

            <a
              href={GITHUB_REPO_URL}
              target="_blank"
              rel="noopener noreferrer"
              className="hp-btn hp-btn-light"
            >
              <GitHubMark size={17} />
              <span>GitHub</span>
              <ArrowRight size={17} className="hp-btn-arrow" />
            </a>
          </div>
        </section>

        {/* 3b. Continuous Glowing 3-Step Conduit */}
        <OnboardingDiagram />

        {/* 3c. Closing Finale with Dawn Arc Horizon Echo */}
        <section className="hp-finale" aria-label="开始使用 tokshare">
          <svg
            className="hp-finale-arc"
            viewBox="0 0 920 460"
            fill="none"
            aria-hidden="true"
          >
            <defs>
              <linearGradient id="hp-finale-grad" x1="0%" y1="50%" x2="100%" y2="50%">
                <stop offset="0%" stopColor="#3b82f6" stopOpacity="0.85" />
                <stop offset="48%" stopColor="#f59e0b" stopOpacity="0.85" />
                <stop offset="100%" stopColor="#14b8a6" stopOpacity="0.95" />
              </linearGradient>
              <filter
                id="hp-finale-blur"
                filterUnits="userSpaceOnUse"
                x="-120"
                y="-120"
                width="1160"
                height="700"
              >
                <feGaussianBlur stdDeviation="28" />
              </filter>
            </defs>
            <path
              d="M 80 420 A 380 380 0 0 1 840 420"
              stroke="url(#hp-finale-grad)"
              strokeWidth="42"
              strokeOpacity="0.34"
              filter="url(#hp-finale-blur)"
            />
            <path
              d="M 80 420 A 380 380 0 0 1 840 420"
              stroke="url(#hp-finale-grad)"
              strokeWidth="4"
              strokeOpacity="0.82"
            />
          </svg>

          <div className="hp-wrap hp-finale-inner">
            <h2 className="hp-finale-slogan">每一份 AI 额度，都看得见</h2>
            <EntryActions isLoggedIn={isLoggedIn} />
          </div>
        </section>
      </main>

      <footer className="hp-footer">
        <div className="hp-wrap hp-footer-inner">
          <span className="hp-footer-brand">tokshare</span>
          <div className="hp-footer-links">
            <a href={GITHUB_REPO_URL} target="_blank" rel="noopener noreferrer">
              GitHub
            </a>
            <Link to="/site-admin">站点管理</Link>
          </div>
        </div>
      </footer>
    </div>
  );
}
