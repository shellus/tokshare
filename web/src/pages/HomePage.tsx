import { ActionIcon, useComputedColorScheme, useMantineColorScheme } from '@mantine/core';
import { Link } from 'react-router-dom';
import { ArrowRight, Moon, Sun } from 'lucide-react';
import { GitHubMark, TokshareEmblem } from '../components/homepage/BrandIcons';
import { FeatureShowcase } from '../components/homepage/FeatureShowcase';
import { LiveQuotaDemo } from '../components/homepage/LiveQuotaDemo';
import { OnboardingDiagram } from '../components/homepage/OnboardingDiagram';
import { useSession } from '../context/SessionContext';
import { GITHUB_REPO_URL } from '../utils/installCmd';
import '../styles/homepage.css';

function EntryActions({ isLoggedIn }: { isLoggedIn: boolean }) {
  return (
    <div className="hp-cta-group">
      {isLoggedIn ? (
        <Link to="/me" className="hp-btn hp-btn-primary">
          <span>进入控制台</span>
          <ArrowRight size={17} className="hp-btn-arrow" />
        </Link>
      ) : (
        <Link to="/login" className="hp-btn hp-btn-primary">
          <span>开始使用</span>
          <ArrowRight size={17} className="hp-btn-arrow" />
        </Link>
      )}

      <a
        href={GITHUB_REPO_URL}
        target="_blank"
        rel="noopener noreferrer"
        className="hp-btn hp-btn-secondary"
      >
        <GitHubMark size={17} />
        <span>GitHub</span>
      </a>
    </div>
  );
}

export default function HomePage() {
  const { session } = useSession();
  const { setColorScheme } = useMantineColorScheme();
  const computedColorScheme = useComputedColorScheme('light', { getInitialValueInEffect: true });
  const isDark = computedColorScheme === 'dark';
  const isLoggedIn = session?.type === 'user';

  return (
    <div className="hp-page">
      {/* Ambient architectural background (decorative only, pointer-events: none) */}
      <div className="hp-ambient" aria-hidden="true">
        <div className="hp-ambient-grid" />
        <div className="hp-ambient-glow" />
        <div className="hp-ambient-glow-warm" />
      </div>

      {/* Minimal sticky brochure topbar */}
      <header className="hp-topbar">
        <div className="hp-container hp-topbar-inner">
          <Link to="/" className="hp-brand-link">
            <span className="hp-brand-emblem">
              <TokshareEmblem size={15} />
            </span>
            <span>tokshare</span>
          </Link>

          <div className="hp-topbar-actions">
            <a
              href={GITHUB_REPO_URL}
              target="_blank"
              rel="noopener noreferrer"
              className="hp-nav-link hp-topbar-github"
            >
              <GitHubMark size={16} />
              <span>GitHub</span>
            </a>

            <ActionIcon
              variant="subtle"
              color="gray"
              size="lg"
              aria-label={isDark ? '切换浅色主题' : '切换深色主题'}
              title={isDark ? '切换浅色主题' : '切换深色主题'}
              onClick={() => setColorScheme(isDark ? 'light' : 'dark')}
            >
              {isDark ? <Sun size={18} /> : <Moon size={18} />}
            </ActionIcon>

            <Link to={isLoggedIn ? '/me' : '/login'} className="hp-btn hp-btn-primary hp-btn-sm">
              <span>{isLoggedIn ? '进入控制台' : '开始使用'}</span>
            </Link>
          </div>
        </div>
      </header>

      <main>
        <div className="hp-container">
          {/* 1. Hero */}
          <section className="hp-hero" aria-label="产品概览">
            <div className="hp-hero-grid">
              <div className="hp-hero-copy">
                <div className="hp-hero-brand-row">
                  <span className="hp-brand-emblem hp-brand-emblem-lg" aria-hidden="true">
                    <TokshareEmblem size={21} />
                  </span>
                  <h1 className="hp-hero-title">tokshare</h1>
                </div>

                <p className="hp-hero-slogan">
                  每一份 AI 额度，
                  <span className="hp-hero-slogan-accent">都看得见</span>
                </p>

                <EntryActions isLoggedIn={isLoggedIn} />
              </div>

              <LiveQuotaDemo />
            </div>
          </section>

          {/* 2. Four Feature Cards (Fixed Order) */}
          <FeatureShowcase />

          {/* 3a. Open Source Banner */}
          <section className="hp-section" aria-label="开源与自部署">
            <div className="hp-oss-banner">
              <div className="hp-oss-copy">
                <h2 className="hp-oss-title">开源 · 可审计 · 可自己部署</h2>
                <p className="hp-oss-sub">客户端代码全部公开，想用自己的服务器也行</p>
              </div>

              <a
                href={GITHUB_REPO_URL}
                target="_blank"
                rel="noopener noreferrer"
                className="hp-btn hp-oss-btn"
              >
                <GitHubMark size={17} />
                <span>GitHub</span>
                <ArrowRight size={16} />
              </a>
            </div>
          </section>

          {/* 3b. Onboarding Concept Diagram */}
          <OnboardingDiagram />
        </div>

        {/* 3c. Closing Slogan + Entry Buttons */}
        <section className="hp-closing" aria-label="开始使用 tokshare">
          <div className="hp-container hp-closing-inner">
            <h2 className="hp-closing-slogan">每一份 AI 额度，都看得见</h2>
            <EntryActions isLoggedIn={isLoggedIn} />
          </div>
        </section>
      </main>

      <footer className="hp-footer">
        <div className="hp-container hp-footer-inner">
          <span>tokshare</span>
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
