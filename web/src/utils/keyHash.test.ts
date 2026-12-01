import { describe, expect, it, vi } from 'vitest';
import { buildShareHashUrl, extractAndClearHashKey, type WindowLike } from './keyHash';

describe('keyHash fragment extraction & immediate removal', () => {
  it('extracts #key= and immediately clears it from the URL via replaceState', () => {
    const replaceState = vi.fn();
    const win: WindowLike = {
      location: {
        pathname: '/',
        search: '',
        hash: '#key=abcd-1234-efgh',
      },
      history: { replaceState },
    };

    const key = extractAndClearHashKey(win);
    expect(key).toBe('ABCD1234EFGH');
    expect(replaceState).toHaveBeenCalledTimes(1);
    expect(replaceState).toHaveBeenCalledWith(null, '', '/');
  });

  it('preserves unrelated query and remaining hash params while stripping key', () => {
    const replaceState = vi.fn();
    const win: WindowLike = {
      location: {
        pathname: '/pool/pol_demo',
        search: '?range=7d',
        hash: '#key=wxyz-5678-mnpr&section=cycles',
      },
      history: { replaceState },
    };

    const key = extractAndClearHashKey(win);
    expect(key).toBe('WXYZ5678MNPR');
    expect(replaceState).toHaveBeenCalledWith(null, '', '/pool/pol_demo?range=7d#section=cycles');
  });

  it('does nothing when no #key= fragment is present', () => {
    const replaceState = vi.fn();
    const win: WindowLike = {
      location: {
        pathname: '/me',
        search: '?range=7d',
        hash: '',
      },
      history: { replaceState },
    };

    expect(extractAndClearHashKey(win)).toBeNull();
    expect(replaceState).not.toHaveBeenCalled();
  });

  it('builds share URLs using #key= fragment and never query string', () => {
    const url = buildShareHashUrl('https://demo.example.invalid/', 'abcd1234efgh');
    expect(url).toBe('https://demo.example.invalid/#key=ABCD-1234-EFGH');
    expect(url).not.toContain('?');
  });
});
