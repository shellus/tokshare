// Fixed 8-color categorical palette for pool members.
// Visually distinct from official gauge (neutral/amber/red) and gap diagonal hatch.

const MEMBER_COLOR_VARS = [
  'var(--member-0)',
  'var(--member-1)',
  'var(--member-2)',
  'var(--member-3)',
  'var(--member-4)',
  'var(--member-5)',
  'var(--member-6)',
  'var(--member-7)',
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
 * 为池内成员生成稳定的颜色映射：按传入顺序优先无冲突分配，保证同一池内成员颜色固定且不重色（<= 8 人）。
 */
export function buildMemberColorMap(userIds: string[]): Record<string, string> {
  const unique = Array.from(new Set(userIds.filter(Boolean))).sort();
  const map: Record<string, string> = {};
  unique.forEach((uid, idx) => {
    map[uid] = MEMBER_COLOR_VARS[idx % MEMBER_COLOR_VARS.length];
  });
  return map;
}

export function getMemberColor(userId: string, colorMap?: Record<string, string>): string {
  if (colorMap && colorMap[userId]) {
    return colorMap[userId];
  }
  return MEMBER_COLOR_VARS[hashMemberIndex(userId)];
}
