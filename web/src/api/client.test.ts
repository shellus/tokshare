import { afterEach, describe, expect, it, vi } from 'vitest';
import { api, ApiError } from './client';

function mockFetchOnce(status: number, body?: unknown) {
  const fn = vi.fn().mockResolvedValue({
    ok: status >= 200 && status < 300,
    status,
    headers: new Headers(body !== undefined ? { 'content-type': 'application/json; charset=utf-8' } : {}),
    json: async () => body,
  });
  vi.stubGlobal('fetch', fn);
  return fn;
}

afterEach(() => {
  vi.unstubAllGlobals();
});

describe('v1.1 API client contract', () => {
  it('calls POST /api/v1/auth/register with username, password, optional name', async () => {
    const fetchMock = mockFetchOnce(201, {
      type: 'user',
      user: { id: 'usr_1', name: 'Alice', username: 'alice', has_password: true, created_at: 1000 },
    });

    const res = await api.register({ username: 'alice', password: 'secret-password', name: 'Alice' });
    expect(res.type).toBe('user');
    expect(res.user?.username).toBe('alice');
    expect(fetchMock).toHaveBeenCalledWith(
      '/api/v1/auth/register',
      expect.objectContaining({
        method: 'POST',
        body: JSON.stringify({ username: 'alice', password: 'secret-password', name: 'Alice' }),
      }),
    );
  });

  it('calls POST /api/v1/session with username+password or personal key', async () => {
    const fetchPw = mockFetchOnce(200, {
      type: 'user',
      user: { id: 'usr_1', name: 'Alice', username: 'alice', has_password: true, created_at: 1000 },
    });
    await api.loginWithPassword('alice', 'secret-password');
    expect(fetchPw).toHaveBeenCalledWith(
      '/api/v1/session',
      expect.objectContaining({
        method: 'POST',
        body: JSON.stringify({ username: 'alice', password: 'secret-password' }),
      }),
    );

    mockFetchOnce(400, {
      code: 'pool_key_not_allowed',
      message: '拼车 KEY 用于加入，请登录后加入',
    });
    await expect(api.loginWithKey('WXYZ-5678-MNPR')).rejects.toMatchObject({
      name: 'ApiError',
      status: 400,
      code: 'pool_key_not_allowed',
      message: '拼车 KEY 用于加入，请登录后加入',
    });
  });

  it('calls GET /api/v1/me/key and surfaces 404 key_unavailable', async () => {
    mockFetchOnce(200, { key: 'ABCD1234EFGH', key_formatted: 'ABCD-1234-EFGH' });
    const ok = await api.getMeKey();
    expect(ok.key_formatted).toBe('ABCD-1234-EFGH');

    mockFetchOnce(404, { code: 'key_unavailable', message: 'KEY 原文不可用' });
    try {
      await api.getMeKey();
      expect.fail('expected ApiError');
    } catch (err) {
      expect(err).toBeInstanceOf(ApiError);
      expect((err as ApiError).isNotFound).toBe(true);
      expect((err as ApiError).code).toBe('key_unavailable');
    }
  });

  it('calls PATCH /api/v1/me/credentials, POST /api/v1/pools with nickname, and GET /api/v1/invites/:key', async () => {
    const fetchCred = mockFetchOnce(200, {
      id: 'usr_1',
      name: 'Alice',
      username: 'alice_new',
      has_password: true,
      created_at: 1000,
    });
    await api.updateMeCredentials({ username: 'alice_new', current_password: 'old-password' });
    expect(fetchCred).toHaveBeenCalledWith(
      '/api/v1/me/credentials',
      expect.objectContaining({
        method: 'PATCH',
        body: JSON.stringify({ username: 'alice_new', current_password: 'old-password' }),
      }),
    );

    const fetchPool = mockFetchOnce(201, {
      id: 'pol_1',
      name: '研发组',
      provider: 'google',
      quota_tier: 'antigravity-ultra-20x',
      key: 'WXYZ5678MNPR',
      key_formatted: 'WXYZ-5678-MNPR',
      created_at: 2000,
    });
    await api.createPool('研发组', 'Alice', 'google', 'antigravity-ultra-20x');
    expect(fetchPool).toHaveBeenCalledWith(
      '/api/v1/pools',
      expect.objectContaining({
        method: 'POST',
        body: JSON.stringify({
          name: '研发组',
          nickname: 'Alice',
          provider: 'google',
          quota_tier: 'antigravity-ultra-20x',
        }),
      }),
    );

    const fetchInvite = mockFetchOnce(200, { pool_name: '研发组', member_count: 3 });
    const inv = await api.getInviteInfo('WXYZ-5678-MNPR');
    expect(inv).toEqual({ pool_name: '研发组', member_count: 3 });
    expect(fetchInvite).toHaveBeenCalledWith(
      '/api/v1/invites/WXYZ-5678-MNPR',
      expect.any(Object),
    );
  });
});
