import { describe, expect, it, beforeEach } from 'vitest';
import {
  readStoredFilters,
  resolveInitialFilters,
  writeStoredFilters,
  type FilterSchema,
} from './useUrlFilterState';

const TEST_SCHEMA: FilterSchema<{ range: string; status: string; q: string; page: string }> = {
  defaults: {
    range: '7d',
    status: '',
    q: '',
    page: '1',
  },
  validate: {
    range: (v) => (['24h', '7d', '30d', 'all'].includes(v) ? v : null),
    status: (v) => (['online', 'delayed', 'offline'].includes(v) ? v : null),
    page: (v) => (/^[1-9]\d*$/.test(v) ? v : null),
  },
  resetOnFilterChange: { page: '1' },
};

describe('useUrlFilterState pure helpers', () => {
  beforeEach(() => {
    window.localStorage.clear();
  });

  it('prefers explicit URL query params over stored localStorage values', () => {
    writeStoredFilters(
      window.localStorage,
      'test:list:v1',
      { range: '30d', status: 'offline', q: 'old', page: '3' },
      TEST_SCHEMA.defaults,
    );

    const sp = new URLSearchParams('status=online&q=alice');
    const res = resolveInitialFilters(sp, window.localStorage, 'test:list:v1', TEST_SCHEMA);

    expect(res.hasUrlParams).toBe(true);
    expect(res.shouldReplaceUrl).toBe(false);
    expect(res.values).toEqual({
      range: '7d',
      status: 'online',
      q: 'alice',
      page: '1',
    });
  });

  it('restores valid localStorage filters and requests history replace when URL has no params', () => {
    writeStoredFilters(
      window.localStorage,
      'test:list:v1',
      { range: '30d', status: 'offline', q: 'dev-box', page: '2' },
      TEST_SCHEMA.defaults,
    );

    const sp = new URLSearchParams('');
    const res = resolveInitialFilters(sp, window.localStorage, 'test:list:v1', TEST_SCHEMA);

    expect(res.hasUrlParams).toBe(false);
    expect(res.shouldReplaceUrl).toBe(true);
    expect(res.values).toEqual({
      range: '30d',
      status: 'offline',
      q: 'dev-box',
      page: '2',
    });
  });

  it('ignores and cleans up corrupt or incompatible version localStorage entries', () => {
    window.localStorage.setItem('test:bad:v1', '{not-json');
    expect(readStoredFilters(window.localStorage, 'test:bad:v1', TEST_SCHEMA)).toBeNull();
    expect(window.localStorage.getItem('test:bad:v1')).toBeNull();

    window.localStorage.setItem(
      'test:oldver:v1',
      JSON.stringify({ v: 99, params: { status: 'offline' } }),
    );
    expect(readStoredFilters(window.localStorage, 'test:oldver:v1', TEST_SCHEMA)).toBeNull();
    expect(window.localStorage.getItem('test:oldver:v1')).toBeNull();
  });

  it('drops invalid param values while keeping valid ones', () => {
    const sp = new URLSearchParams('range=999d&status=offline&page=0');
    const res = resolveInitialFilters(sp, window.localStorage, 'test:list:v1', TEST_SCHEMA);
    expect(res.values).toEqual({
      range: '7d',
      status: 'offline',
      q: '',
      page: '1',
    });
  });

  it('removes storage entry when all filters match defaults', () => {
    writeStoredFilters(
      window.localStorage,
      'test:list:v1',
      { range: '30d', status: '', q: '', page: '1' },
      TEST_SCHEMA.defaults,
    );
    expect(window.localStorage.getItem('test:list:v1')).not.toBeNull();

    writeStoredFilters(
      window.localStorage,
      'test:list:v1',
      { ...TEST_SCHEMA.defaults },
      TEST_SCHEMA.defaults,
    );
    expect(window.localStorage.getItem('test:list:v1')).toBeNull();
  });

  it('gracefully falls back to defaults when storage is null', () => {
    const sp = new URLSearchParams('');
    const res = resolveInitialFilters(sp, null, 'test:list:v1', TEST_SCHEMA);
    expect(res.values).toEqual(TEST_SCHEMA.defaults);
    expect(res.shouldReplaceUrl).toBe(false);
  });
});
