// Deterministic member color assignment purely from member user_id.
// Independent of list order, active filters, or page; light & dark themes keep the same hue.

const MEMBER_COLOR_VARS = [
  'var(--member-0)',
  'var(--member-1)',
  'var(--member-2)',
  'var(--member-3)',
  'var(--member-4)',
  'var(--member-5)',
  'var(--member-6)',
  'var(--member-7)',
  'var(--member-8)',
  'var(--member-9)',
  'var(--member-10)',
  'var(--member-11)',
] as const;

export function hashMemberIndex(userId: string): number {
  let h = 2166136261;
  for (let i = 0; i < userId.length; i++) {
    h ^= userId.charCodeAt(i);
    h = Math.imul(h, 16777619);
  }
  return (h >>> 0) % MEMBER_COLOR_VARS.length;
}

/**
 * 按成员 user_id 固定分配分类色，与列表顺序、筛选条件、所在页面完全无关。
 */
export function getMemberColor(userId: string): string {
  if (!userId) return MEMBER_COLOR_VARS[0];
  return MEMBER_COLOR_VARS[hashMemberIndex(userId)];
}
