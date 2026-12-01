import { describe, expect, it } from 'vitest';
import {
  formatClockOffset,
  formatDateTime,
  formatKeyDisplay,
  formatRelativeTime,
  formatTokens,
  formatUSD,
  getTzOffsetMinutes,
  normalizeKeyInput,
  tokensTotal,
} from './format';

describe('format utilities', () => {
  it('converts Date.getTimezoneOffset to API tz_offset (east positive, e.g. UTC+8 -> +480)', () => {
    const fakeDateEast8 = { getTimezoneOffset: () => -480 } as Date;
    expect(getTzOffsetMinutes(fakeDateEast8)).toBe(480);

    const fakeDateUTC = { getTimezoneOffset: () => 0 } as Date;
    expect(getTzOffsetMinutes(fakeDateUTC)).toBe(0);

    const fakeDateWest5 = { getTimezoneOffset: () => 300 } as Date;
    expect(getTzOffsetMinutes(fakeDateWest5)).toBe(-300);
  });

  it('formats UTC milliseconds in local time cleanly and handles empty/zero timestamps', () => {
    expect(formatDateTime(0)).toBe('—');
    expect(formatDateTime(null)).toBe('—');
    const formatted = formatDateTime(1764576000000);
    expect(formatted).toMatch(/^\d{4}-\d{2}-\d{2} \d{2}:\d{2}$/);
    const withSec = formatDateTime(1764576000000, true);
    expect(withSec).toMatch(/^\d{4}-\d{2}-\d{2} \d{2}:\d{2}:\d{2}$/);
  });

  it('formats relative times for past, near-now, and future reset windows', () => {
    const now = 1_764_576_000_000;
    expect(formatRelativeTime(0, now)).toBe('从未');
    expect(formatRelativeTime(now - 30_000, now)).toBe('刚刚');
    expect(formatRelativeTime(now - 5 * 60_000, now)).toBe('5 分钟前');
    expect(formatRelativeTime(now - 3 * 3600_000, now)).toBe('3 小时前');
    expect(formatRelativeTime(now + 90 * 60_000, now)).toBe('2 小时后');
  });

  it('normalizes Crockford Base32 keys and formats with hyphens', () => {
    expect(normalizeKeyInput(' abcd-12l4-ofgh ')).toBe('ABCD12140FGH');
    expect(formatKeyDisplay('abcd1234efgh')).toBe('ABCD-1234-EFGH');
    expect(formatKeyDisplay('1234567890abcdef')).toBe('1234-5678-90AB-CDEF');
  });

  it('computes token total excluding reasoning and formats tokens / USD honestly', () => {
    expect(
      tokensTotal({
        input: 1000,
        cache_read: 5000,
        cache_write_5m: 200,
        cache_write_1h: 100,
        output: 400,
        reasoning: 300,
      }),
    ).toBe(6700);

    expect(formatTokens(950)).toBe('950');
    expect(formatTokens(15_400)).toBe('15.4K');
    expect(formatTokens(2_345_678)).toBe('2.35M');

    expect(formatUSD(null, false)).toBe('未定价');
    expect(formatUSD(0, false)).toBe('未定价');
    expect(formatUSD(12.345, true)).toBe('$12.35');
    expect(formatUSD(0.0025, true)).toBe('$0.0025');
  });

  it('formats clock offsets with sign and units', () => {
    expect(formatClockOffset(0)).toBe('0s');
    expect(formatClockOffset(-120)).toBe('0s');
    expect(formatClockOffset(45_000)).toBe('+45s');
    expect(formatClockOffset(-185_000)).toBe('-3m5s');
  });
});
