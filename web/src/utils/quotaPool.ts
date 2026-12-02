// 额度池显示名，与常见号池管理面板的叫法一致（5 小时限额 / 周限额 / 7 天限额）。
// Antigravity 的 Gemini 与第三方模型各自一套额度，名称前缀区分；未知池名原样显示。
const QUOTA_POOL_LABELS: Record<string, string> = {
  'gemini-5h': 'Gemini 5 小时限额',
  'gemini-weekly': 'Gemini 周限额',
  '3p-5h': '第三方模型 5 小时限额',
  '3p-weekly': '第三方模型周限额',
  'codex-5h': 'Codex 5 小时限额',
  'codex-weekly': 'Codex 周限额',
  five_hour: 'Claude 5 小时限额',
  seven_day: 'Claude 7 天限额',
};

export function quotaPoolLabel(pool: string): string {
  return QUOTA_POOL_LABELS[pool] ?? pool;
}
