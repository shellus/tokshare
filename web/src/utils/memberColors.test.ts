import { describe, expect, it } from 'vitest';
import { getMemberColor, hashMemberIndex } from './memberColors';

describe('deterministic member colors', () => {
  it('always returns the same CSS variable for a given userId regardless of context', () => {
    const id = 'usr_fa4978054efcd655';
    const c1 = getMemberColor(id);
    const c2 = getMemberColor(id);
    expect(c1).toBe(c2);
    expect(c1).toMatch(/^var\(--member-(?:[0-9]|1[01])\)$/);
  });

  it('produces valid palette indices across diverse member IDs', () => {
    const ids = ['usr_alice', 'usr_bob', 'usr_carol', 'usr_dave', 'usr_eve'];
    for (const id of ids) {
      const idx = hashMemberIndex(id);
      expect(idx).toBeGreaterThanOrEqual(0);
      expect(idx).toBeLessThan(12);
    }
  });
});
