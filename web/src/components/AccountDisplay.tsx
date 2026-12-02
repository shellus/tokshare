import type { ReactNode } from 'react';
import { KeyRound, Terminal } from 'lucide-react';
import type { UsageSummary } from '../api/types';
import {
  type AccountDisplaySource,
  type AccountMetaMap,
  accountProviderText,
  resolveAccountDisplay,
} from '../utils/accountLabel';
import {
  formatInt,
  formatRelativeTime,
  formatTokens,
  formatUsageCost,
} from '../utils/format';
import { quotaPoolLabel } from '../utils/quotaPool';

function ProviderGlyph({ provider }: { provider: string }) {
  switch (provider) {
    case 'google':
      return (
        <svg
          width="13"
          height="13"
          viewBox="0 0 16 16"
          fill="none"
          aria-hidden="true"
          style={{ flexShrink: 0 }}
        >
          <path
            d="M8 1.5L9.75 6.25L14.5 8L9.75 9.75L8 14.5L6.25 9.75L1.5 8L6.25 6.25L8 1.5Z"
            fill="currentColor"
          />
        </svg>
      );
    case 'openai':
      return (
        <svg
          width="13"
          height="13"
          viewBox="0 0 16 16"
          fill="none"
          aria-hidden="true"
          style={{ flexShrink: 0 }}
        >
          <polygon
            points="8,1.5 13.6,4.75 13.6,11.25 8,14.5 2.4,11.25 2.4,4.75"
            stroke="currentColor"
            strokeWidth="1.6"
            fill="none"
          />
          <circle cx="8" cy="8" r="2.2" fill="currentColor" />
        </svg>
      );
    case 'anthropic':
      return (
        <svg
          width="13"
          height="13"
          viewBox="0 0 16 16"
          fill="none"
          aria-hidden="true"
          style={{ flexShrink: 0 }}
        >
          <path
            d="M6.4 2.5L2.3 13.5H4.4L5.3 10.8H8.6L9.5 13.5H11.6L7.5 2.5H6.4ZM5.9 9L6.95 5.7L8 9H5.9ZM10.4 2.5L13.7 13.5H11.8L8.5 2.5H10.4Z"
            fill="currentColor"
          />
        </svg>
      );
    default:
      return (
        <svg
          width="12"
          height="12"
          viewBox="0 0 16 16"
          fill="none"
          aria-hidden="true"
          style={{ flexShrink: 0 }}
        >
          <circle cx="8" cy="8" r="5" stroke="currentColor" strokeWidth="1.8" />
        </svg>
      );
  }
}

function providerClassName(provider: string): string {
  switch (provider) {
    case 'google':
      return 'provider-google';
    case 'openai':
      return 'provider-openai';
    case 'anthropic':
      return 'provider-anthropic';
    default:
      return 'provider-neutral';
  }
}

export function ProviderBadge({ provider }: { provider: string | undefined | null }) {
  const norm = (provider || '').trim().toLowerCase();
  const label = accountProviderText(norm);
  if (!label) return null;
  return (
    <span className={`account-chip ${providerClassName(norm)}`} data-provider={norm || 'unknown'}>
      <ProviderGlyph provider={norm} />
      <span>{label}</span>
    </span>
  );
}

export interface AccountDisplayProps {
  account: string | AccountDisplaySource | undefined | null;
  metaMap?: AccountMetaMap;
  fallbackLabel?: string | null;
  layout?: 'stacked' | 'inline';
  showQuotaPools?: boolean;
  showPlanTier?: boolean;
  extraBadges?: ReactNode;
}

/**
 * 全站统一的账号显示组件：
 * 直观展示厂商（带图标与独立配色）、类型（登录账号 / API）、用过的客户端，以及邮箱或 API 标识。
 */
export function AccountDisplay({
  account,
  metaMap,
  fallbackLabel,
  layout = 'stacked',
  showQuotaPools = false,
  showPlanTier = false,
  extraBadges,
}: AccountDisplayProps) {
  const info = resolveAccountDisplay(account, metaMap, fallbackLabel);

  if (info.isUnknown) {
    return (
      <span className="account-display-inline" data-account-unknown="true">
        <span className="status-pill delayed">未知账号</span>
      </span>
    );
  }

  const badges = (
    <>
      {info.providerText && <ProviderBadge provider={info.provider} />}
      {info.kindText && (
        <span
          className={`account-chip ${info.kind === 'api' ? 'kind-api' : 'kind-login'}`}
          data-account-kind={info.kind}
        >
          {info.kind === 'api' && <KeyRound size={11} aria-hidden="true" />}
          <span>{info.kindText}</span>
        </span>
      )}
      {info.clientTexts.map((ct, idx) => (
        <span
          key={`${info.clients[idx] || ct}-${idx}`}
          className="account-chip client"
          data-account-client={info.clients[idx] || ct}
        >
          <Terminal size={11} aria-hidden="true" />
          <span>{ct}</span>
        </span>
      ))}
      {showPlanTier && info.planTier && (
        <span className="status-pill accent">{info.planTier}</span>
      )}
      {showQuotaPools &&
        (info.quotaPools.length > 0 ? (
          info.quotaPools.map((pool) => (
            <span key={pool} className="account-chip pool" title={pool}>
              {quotaPoolLabel(pool)}
            </span>
          ))
        ) : (
          <span className="account-chip pool-none">
            {info.kind === 'api' ? '无官方额度池 · 仅计入用量' : '暂无额度池观测'}
          </span>
        ))}
      {extraBadges}
    </>
  );

  const identifierEl = (
    <span
      className={`account-identifier${info.kind === 'api' ? ' api-mono' : ''}`}
      title={info.plainText}
    >
      {info.identifier}
    </span>
  );

  if (layout === 'inline') {
    return (
      <span
        className="account-display-inline"
        data-account-key={info.accountKey || undefined}
        data-provider={info.provider || undefined}
        data-kind={info.kind}
      >
        {badges}
        {identifierEl}
      </span>
    );
  }

  return (
    <div
      className="account-display"
      data-account-key={info.accountKey || undefined}
      data-provider={info.provider || undefined}
      data-kind={info.kind}
    >
      <div className="account-badges-row">{badges}</div>
      {identifierEl}
    </div>
  );
}

export interface AccountSelectOptionProps {
  account: AccountDisplaySource;
  metaMap?: AccountMetaMap;
  showShareDetails?: boolean;
  alreadySharedToPool?: boolean;
}

function formatRecentUsageBrief(usage: UsageSummary | undefined): string {
  if (!usage || usage.events === 0) {
    return '近 7 天暂无用量';
  }
  const cost = formatUsageCost(usage);
  return `近 7 天 ${formatTokens(usage.total_tokens)} Token · ${cost.text}（${formatInt(usage.events)} 条）`;
}

/**
 * 用于 Mantine Select / MultiSelect 的 renderOption，展示统一账号标识；
 * 在共享页启用 showShareDetails 时，额外显示近 7 天用量、最近使用时间与对应额度池。
 */
export function AccountSelectOption({
  account,
  metaMap,
  showShareDetails = false,
  alreadySharedToPool = false,
}: AccountSelectOptionProps) {
  const info = resolveAccountDisplay(account, metaMap);
  const lastUsedAt = account.last_used_at || metaMap?.[info.accountKey]?.lastUsedAt || 0;
  const recentUsage = account.recent_usage ?? metaMap?.[info.accountKey]?.recentUsage;

  return (
    <div className="account-select-option">
      <AccountDisplay
        account={account}
        metaMap={metaMap}
        layout="stacked"
        extraBadges={
          alreadySharedToPool ? (
            <span className="status-pill online">已共享到此池</span>
          ) : undefined
        }
      />
      {showShareDetails && (
        <div className="account-select-option-meta tabular-nums">
          <span>{formatRecentUsageBrief(recentUsage)}</span>
          <span>
            最近使用：{lastUsedAt > 0 ? formatRelativeTime(lastUsedAt) : '暂无用量记录'}
          </span>
          <span>
            额度池：
            {info.quotaPools.length > 0
              ? info.quotaPools.map((p) => quotaPoolLabel(p)).join('、')
              : info.kind === 'api'
                ? '无（API 类，不参与官方周期份额）'
                : '暂无观测'}
          </span>
        </div>
      )}
    </div>
  );
}
