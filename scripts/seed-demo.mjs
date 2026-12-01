#!/usr/bin/env node
/**
 * 合成演示数据写入脚本（仅调用公开 HTTP API，不含任何真实域名、邮箱、IP、凭据）。
 * 构造场景：
 * - 3 个成员（Alice、Bob、Carol），5 台主机（含在线、延迟、离线、不同 OS）
 * - 混合拼车：Alice/Bob 各自登录账号 + Carol 共用席位合并为一个 Google 家庭组，另有共登 Claude 账号与未共享私有 API 账号
 * - 多周期观测（5h + 7d）与事件，含未知账号事件用于验证手动指定
 * - 若提供 --admin-password，同时写入若干合成价格规则
 *
 * 用法：
 *   node scripts/seed-demo.mjs --server http://127.0.0.1:8080 [--admin-password <密码>]
 */

const args = process.argv.slice(2);
function getArg(name, fallback = '') {
  const idx = args.indexOf(name);
  if (idx >= 0 && idx + 1 < args.length) return args[idx + 1];
  return fallback;
}

const server = getArg('--server', 'http://127.0.0.1:8080').replace(/\/$/, '');
const adminPassword = getArg('--admin-password', '');

async function req(method, path, { body, bearer, headers = {} } = {}) {
  const h = { ...headers };
  if (bearer) h['Authorization'] = `Bearer ${bearer}`;
  if (body !== undefined) h['Content-Type'] = 'application/json; charset=utf-8';
  const res = await fetch(`${server}${path}`, {
    method,
    headers: h,
    body: body !== undefined ? JSON.stringify(body) : undefined,
  });
  const text = await res.text();
  let json = null;
  try {
    json = text ? JSON.parse(text) : null;
  } catch {
    json = text;
  }
  if (!res.ok) {
    throw new Error(`${method} ${path} -> HTTP ${res.status}: ${JSON.stringify(json)}`);
  }
  return { status: res.status, json, headers: res.headers };
}

function makeEvent({
  id,
  ts,
  client,
  accountRef,
  confidence,
  model,
  input,
  cacheRead,
  cacheWrite5m = 0,
  output,
  reasoning = 0,
  clockOffset = 0,
}) {
  return {
    event_id: id,
    ts,
    client,
    client_version: '1.2.0',
    parser_version: 1,
    clock_offset: clockOffset,
    account_ref: accountRef,
    account_confidence: confidence,
    model,
    session: id.slice(-12).padStart(12, '0'),
    input,
    cache_read: cacheRead,
    cache_write_5m: cacheWrite5m,
    cache_write_1h: 0,
    output,
    reasoning,
  };
}

async function main() {
  const now = Date.now();
  const min = 60 * 1000;
  const hour = 60 * min;
  const day = 24 * hour;

  // 1. 创建 3 个个人空间 + 1 个拼车池
  const alice = (await req('POST', '/api/v1/users', { body: { name: 'Alice 工作空间' } })).json;
  const bob = (await req('POST', '/api/v1/users', { body: { name: 'Bob 工作空间' } })).json;
  const carol = (await req('POST', '/api/v1/users', { body: { name: 'Carol 工作空间' } })).json;
  const pool = (await req('POST', '/api/v1/pools', { body: { name: '核心研发拼车组' } })).json;

  // 2. 成员加入拼车池
  await req('POST', '/api/v1/me/pools', {
    bearer: alice.key,
    body: { pool_key: pool.key, nickname: 'Alice' },
  });
  await req('POST', '/api/v1/me/pools', {
    bearer: bob.key,
    body: { pool_key: pool.key, nickname: 'Bob' },
  });
  await req('POST', '/api/v1/me/pools', {
    bearer: carol.key,
    body: { pool_key: pool.key, nickname: 'Carol' },
  });

  // 合成账号定义
  const accAliceGoogle = {
    key: 'login|google|alice-fam@example.invalid|',
    provider: 'google',
    kind: 'login',
    label: 'alice-fam@example.invalid',
    plan_tier: 'ultra',
  };
  const accBobGoogle = {
    key: 'login|google|bob-fam@example.invalid|',
    provider: 'google',
    kind: 'login',
    label: 'bob-fam@example.invalid',
    plan_tier: 'ultra',
  };
  const accSharedGoogle = {
    key: 'login|google|shared-seat@example.invalid|',
    provider: 'google',
    kind: 'login',
    label: 'shared-seat@example.invalid',
    plan_tier: 'ultra',
  };
  const accSharedClaude = {
    key: 'login|anthropic|shared-claude@example.invalid|org-demo',
    provider: 'anthropic',
    kind: 'login',
    label: 'shared-claude@example.invalid',
    plan_tier: 'max',
  };
  const accAlicePrivateApi = {
    key: 'api|https://private-api.example.invalid|sk-p-a1b2c3d4',
    provider: 'openai',
    kind: 'api',
    label: 'https://private-api.example.invalid sk-p-a1b2c3d4',
  };

  // 3. Alice 主机 1（在线 linux/amd64）：上报多周期事件 + 观测
  const aliceWsEvents = [];
  for (let d = 5; d >= 0; d--) {
    const baseTs = now - d * day - 2 * hour;
    aliceWsEvents.push(
      makeEvent({
        id: `evt-alice-ws-g-${d}-1`,
        ts: baseTs,
        client: 'antigravity-cli',
        accountRef: accAliceGoogle.key,
        confidence: 'exact',
        model: 'gemini-2.5-pro-high',
        input: 82_000 + d * 7_000,
        cacheRead: 420_000 + d * 25_000,
        cacheWrite5m: 18_000,
        output: 26_000 + d * 2_000,
        reasoning: 9_500,
      }),
      makeEvent({
        id: `evt-alice-ws-c-${d}-2`,
        ts: baseTs + 40 * min,
        client: 'claude-code',
        accountRef: accSharedClaude.key,
        confidence: 'exact',
        model: 'claude-sonnet-4-5',
        input: 45_000 + d * 4_000,
        cacheRead: 680_000 + d * 30_000,
        cacheWrite5m: 42_000,
        output: 19_000,
      }),
      makeEvent({
        id: `evt-alice-ws-priv-${d}-3`,
        ts: baseTs + 70 * min,
        client: 'codex',
        accountRef: accAlicePrivateApi.key,
        confidence: 'exact',
        model: 'gpt-5.2-codex',
        input: 36_000,
        cacheRead: 90_000,
        output: 12_500,
        reasoning: 4_100,
      }),
    );
  }

  const aliceObs = [
    // 上一个已结束 5h 周期
    {
      account_ref: accAliceGoogle.key,
      quota_pool: 'gemini_5h',
      used_fraction: 0.78,
      reset_at: now - 1 * hour,
      window_minutes: 300,
      observed_at: now - 2 * hour,
      clock_offset: 0,
      client: 'antigravity-cli',
      plan_tier: 'ultra',
    },
    // 当前进行中 5h 周期
    {
      account_ref: accAliceGoogle.key,
      quota_pool: 'gemini_5h',
      used_fraction: 0.62,
      reset_at: now + 2 * hour,
      window_minutes: 300,
      observed_at: now - 2 * min,
      clock_offset: 0,
      client: 'antigravity-cli',
      plan_tier: 'ultra',
    },
    // 当前 7d 周期
    {
      account_ref: accAliceGoogle.key,
      quota_pool: 'gemini_7d',
      used_fraction: 0.54,
      reset_at: now + 2 * day,
      window_minutes: 10080,
      observed_at: now - 2 * min,
      clock_offset: 0,
      client: 'antigravity-cli',
      plan_tier: 'ultra',
    },
    {
      account_ref: accSharedClaude.key,
      quota_pool: 'seven_day',
      used_fraction: 0.41,
      reset_at: now + 3 * day,
      window_minutes: 10080,
      observed_at: now - 2 * min,
      clock_offset: 0,
      client: 'claude-code',
      plan_tier: 'max',
    },
  ];

  await req('POST', '/api/v1/ingest', {
    bearer: alice.key,
    body: {
      protocol: 1,
      sent_at: now,
      heartbeat: {
        host_id: 'host-alice-ws',
        hostname: 'alice-workstation',
        os: 'linux',
        arch: 'amd64',
        agent_version: '0.2.1',
        channel: 'stable',
        update_status: 'ok',
        pending: 0,
        backfilling: false,
      },
      accounts: [accAliceGoogle, accSharedClaude, accAlicePrivateApi],
      events: aliceWsEvents,
      observations: aliceObs,
    },
  });

  // 4. Alice 主机 2（darwin/arm64，含未知账号事件 + 时钟偏差提示）
  await req('POST', '/api/v1/ingest', {
    bearer: alice.key,
    body: {
      protocol: 1,
      sent_at: now + 180_000, // +3 分钟偏差，触发 clock_skew_warning
      heartbeat: {
        host_id: 'host-alice-mbp',
        hostname: 'alice-macbook',
        os: 'darwin',
        arch: 'arm64',
        agent_version: '0.2.1',
        channel: 'beta',
        update_status: 'ok',
        parse_errors: { 'antigravity-app': 2 },
        pending: 3,
        backfilling: false,
      },
      accounts: [accAliceGoogle],
      events: [
        makeEvent({
          id: 'evt-alice-mbp-unk-1',
          ts: now - 14 * hour,
          client: 'claude-code',
          accountRef: '',
          confidence: 'unknown',
          model: 'claude-sonnet-4-5',
          input: 24_000,
          cacheRead: 110_000,
          output: 8_200,
          clockOffset: 180_000,
        }),
        makeEvent({
          id: 'evt-alice-mbp-unk-2',
          ts: now - 12 * hour,
          client: 'claude-code',
          accountRef: '',
          confidence: 'unknown',
          model: 'claude-sonnet-4-5',
          input: 31_000,
          cacheRead: 160_000,
          output: 11_400,
          clockOffset: 180_000,
        }),
        makeEvent({
          id: 'evt-alice-mbp-g-1',
          ts: now - 3 * hour,
          client: 'antigravity-app',
          accountRef: accAliceGoogle.key,
          confidence: 'inferred',
          model: 'gemini-2.5-pro-medium',
          input: 41_000,
          cacheRead: 210_000,
          output: 14_300,
          reasoning: 5_200,
          clockOffset: 180_000,
        }),
      ],
    },
  });

  // 5. Bob 主机 1（在线 windows/amd64）+ 主机 2（模拟离线 linux/amd64）
  const bobEvents = [];
  for (let d = 4; d >= 0; d--) {
    const baseTs = now - d * day - 90 * min;
    bobEvents.push(
      makeEvent({
        id: `evt-bob-win-g-${d}-1`,
        ts: baseTs,
        client: 'antigravity-cli',
        accountRef: accBobGoogle.key,
        confidence: 'exact',
        model: 'gemini-2.5-pro-high',
        input: 58_000 + d * 5_000,
        cacheRead: 290_000 + d * 18_000,
        output: 19_200,
        reasoning: 6_800,
      }),
      makeEvent({
        id: `evt-bob-win-c-${d}-2`,
        ts: baseTs + 25 * min,
        client: 'claude-code',
        accountRef: accSharedClaude.key,
        confidence: 'exact',
        model: 'claude-opus-4-6',
        input: 32_000,
        cacheRead: 490_000,
        cacheWrite5m: 28_000,
        output: 14_500,
      }),
    );
  }

  await req('POST', '/api/v1/ingest', {
    bearer: bob.key,
    body: {
      protocol: 1,
      sent_at: now,
      heartbeat: {
        host_id: 'host-bob-win',
        hostname: 'bob-desktop',
        os: 'windows',
        arch: 'amd64',
        agent_version: '0.2.1',
        channel: 'stable',
        update_status: 'ok',
        pending: 0,
        backfilling: false,
      },
      accounts: [accBobGoogle, accSharedClaude],
      events: bobEvents,
      observations: [
        {
          account_ref: accBobGoogle.key,
          quota_pool: 'gemini_5h',
          used_fraction: 0.61,
          reset_at: now + 2 * hour,
          window_minutes: 300,
          observed_at: now - 3 * min,
          clock_offset: 0,
          client: 'antigravity-cli',
          plan_tier: 'ultra',
        },
        {
          account_ref: accBobGoogle.key,
          quota_pool: 'gemini_7d',
          used_fraction: 0.54,
          reset_at: now + 2 * day,
          window_minutes: 10080,
          observed_at: now - 3 * min,
          clock_offset: 0,
          client: 'antigravity-cli',
          plan_tier: 'ultra',
        },
      ],
    },
  });

  // 6. Carol 主机（darwin/arm64）
  await req('POST', '/api/v1/ingest', {
    bearer: carol.key,
    body: {
      protocol: 1,
      sent_at: now,
      heartbeat: {
        host_id: 'host-carol-mac',
        hostname: 'carol-macbook',
        os: 'darwin',
        arch: 'arm64',
        agent_version: '0.2.0',
        channel: 'stable',
        update_status: 'ok',
        pending: 0,
        backfilling: false,
      },
      accounts: [accSharedGoogle],
      events: [
        makeEvent({
          id: 'evt-carol-g-1',
          ts: now - 2 * day,
          client: 'antigravity-cli',
          accountRef: accSharedGoogle.key,
          confidence: 'exact',
          model: 'gemini-2.5-pro-high',
          input: 44_000,
          cacheRead: 195_000,
          output: 12_800,
          reasoning: 3_400,
        }),
        makeEvent({
          id: 'evt-carol-g-2',
          ts: now - 3 * hour,
          client: 'antigravity-cli',
          accountRef: accSharedGoogle.key,
          confidence: 'exact',
          model: 'gemini-experimental-custom',
          input: 28_000,
          cacheRead: 75_000,
          output: 7_200,
        }),
      ],
      observations: [
        {
          account_ref: accSharedGoogle.key,
          quota_pool: 'gemini_7d',
          used_fraction: 0.53,
          reset_at: now + 2 * day,
          window_minutes: 10080,
          observed_at: now - 15 * min,
          clock_offset: 0,
          client: 'antigravity-cli',
          plan_tier: 'ultra',
        },
      ],
    },
  });

  // 7. 各自把需要拼车的账号共享到拼车池（Alice 刻意保留 private-api 不共享）
  const aliceAccs = (await req('GET', '/api/v1/me/accounts', { bearer: alice.key })).json.accounts;
  for (const acc of aliceAccs) {
    if (acc.key === accAliceGoogle.key || acc.key === accSharedClaude.key) {
      await req('POST', '/api/v1/me/shares', {
        bearer: alice.key,
        body: { pool_id: pool.id, account_id: acc.id },
      });
    }
  }

  const bobAccs = (await req('GET', '/api/v1/me/accounts', { bearer: bob.key })).json.accounts;
  for (const acc of bobAccs) {
    await req('POST', '/api/v1/me/shares', {
      bearer: bob.key,
      body: { pool_id: pool.id, account_id: acc.id },
    });
  }

  const carolAccs = (await req('GET', '/api/v1/me/accounts', { bearer: carol.key })).json.accounts;
  for (const acc of carolAccs) {
    await req('POST', '/api/v1/me/shares', {
      bearer: carol.key,
      body: { pool_id: pool.id, account_id: acc.id },
    });
  }

  // 8. 池管理员将 3 个 Google 登录账号合并为“Google 家庭组（混合）”
  await req('POST', `/api/v1/pools/${encodeURIComponent(pool.id)}/admin/quota-groups/merge`, {
    headers: { 'X-Pool-Admin-Code': pool.admin_code },
    body: {
      name: 'Google 家庭组',
      account_keys: [accAliceGoogle.key, accBobGoogle.key, accSharedGoogle.key],
      effective_at: 0,
    },
  });

  // 9. 若提供了站点管理员密码，则写入几条合成站点价格规则
  let sitePricesSeeded = 0;
  if (adminPassword) {
    const loginRes = await req('POST', '/api/v1/site-admin/session', {
      body: { password: adminPassword },
    });
    const setCookie = loginRes.headers.get('set-cookie') || '';
    const cookiePair = setCookie.split(';')[0];
    if (cookiePair) {
      const origin = new URL(server).origin;
      const samplePrices = [
        {
          model_pattern: 'claude-sonnet-4-5',
          effective_from: Date.UTC(2025, 0, 1),
          input_per_mtok: 3.0,
          cache_read_per_mtok: 0.3,
          cache_write_5m_per_mtok: 3.75,
          cache_write_1h_per_mtok: 6.0,
          output_per_mtok: 15.0,
          long_context_threshold: 200000,
          long_input_per_mtok: 6.0,
          long_cache_read_per_mtok: 0.6,
          long_cache_write_5m_per_mtok: 7.5,
          long_cache_write_1h_per_mtok: 12.0,
          long_output_per_mtok: 22.5,
          source_url: 'https://docs.example.invalid/pricing/anthropic',
        },
        {
          model_pattern: 'gemini-2.5-pro',
          effective_from: Date.UTC(2025, 0, 1),
          input_per_mtok: 1.25,
          cache_read_per_mtok: 0.31,
          cache_write_5m_per_mtok: 0,
          cache_write_1h_per_mtok: 0,
          output_per_mtok: 10.0,
          long_context_threshold: 200000,
          long_input_per_mtok: 2.5,
          long_cache_read_per_mtok: 0.625,
          long_cache_write_5m_per_mtok: 0,
          long_cache_write_1h_per_mtok: 0,
          long_output_per_mtok: 15.0,
          source_url: 'https://docs.example.invalid/pricing/google',
        },
      ];
      for (const rule of samplePrices) {
        await req('POST', '/api/v1/site-admin/prices', {
          headers: { Cookie: cookiePair, Origin: origin },
          body: rule,
        });
        sitePricesSeeded++;
      }
    }
  }

  console.log(
    JSON.stringify(
      {
        server,
        alice: { id: alice.id, key: alice.key_formatted },
        bob: { id: bob.id, key: bob.key_formatted },
        carol: { id: carol.id, key: carol.key_formatted },
        pool: {
          id: pool.id,
          name: pool.name,
          key: pool.key_formatted,
          admin_code: pool.admin_code_formatted,
        },
        site_prices_seeded: sitePricesSeeded,
      },
      null,
      2,
    ),
  );
}

main().catch((err) => {
  console.error(err);
  process.exit(1);
});
