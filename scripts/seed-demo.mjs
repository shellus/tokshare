#!/usr/bin/env node
/**
 * 合成演示数据写入脚本（仅调用公开 HTTP API，不含任何真实域名、邮箱、IP、凭据）。
 * 构造完整周期与边界场景：
 * - 3 个成员（Alice、Bob、Carol），4 台主机（含不同 OS、时钟偏差与解析错误提示）
 * - 混合拼车：Alice/Bob 各自登录账号 + Carol 共用席位合并为一个 Google 家庭组
 * - Google 家庭组 gemini-5h：5 个已结束完整周期（K 已校准）+ 1 个当前进行中周期（含估算缺口、可疑区间、Bob 多账号展开、未定价模型、未匹配模型、空模型 "" 事件）
 * - Google 家庭组 gemini-weekly：Alice 与 Bob 持续 >30 分钟给出不同重置时间（触发冲突观测）
 * - 共登 Claude 账号 five_hour：2 个已结束周期（样本不足 2/5）+ 1 个当前周期（官方用量达 99.6%+，含耗尽后用量）
 * - 同邮箱双厂商账号：alice-fam@example.invalid 同时登录 Google（Antigravity CLI）与 OpenAI（Codex），验证界面清晰区分厂商/客户端/额度池
 * - 共享 API 账号（无官方观测，触发自然窗口 / 非官方周期）
 * - 个人空间：同邮箱双工作空间账号区分（org-alpha / org-beta）、未共享私有 API 账号、未知账号事件
 * - 若提供 --admin-password，同时写入合成站点价格覆盖规则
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
  cacheRead = 0,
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

  // 1. Alice 用用户名密码注册（可登录网页），Bob、Carol 模拟 CLI 匿名创建；Alice 创建拼车池并自动成为所有者
  await req('POST', '/api/v1/auth/register', {
    body: { username: 'alice', password: 'alice-demo-pass', name: 'Alice' },
  });
  const login = await req('POST', '/api/v1/session', { body: { username: 'alice', password: 'alice-demo-pass' } });
  const aliceCookie = login.headers.get('set-cookie').split(';')[0];
  const aliceKey = (await req('GET', '/api/v1/me/key', { headers: { Cookie: aliceCookie } })).json;
  const alice = { key: aliceKey.key };
  const bob = (await req('POST', '/api/v1/users', { body: { name: 'Bob' } })).json;
  const carol = (await req('POST', '/api/v1/users', { body: { name: 'Carol' } })).json;
  const pool = (
    await req('POST', '/api/v1/pools', { bearer: alice.key, body: { name: '核心研发拼车组', nickname: 'Alice' } })
  ).json;

  // 2. 合成账号定义（全部使用 RFC 2606 example.invalid 域名与合成指纹）
  const accAliceGoogle = {
    key: 'login|google|alice-fam@example.invalid|',
    provider: 'google',
    kind: 'login',
    label: 'alice-fam@example.invalid',
    plan_tier: 'Google AI Ultra',
  };
  // Alice 个人私有的 Antigravity Pro 账号（不共享；观测 plan_tier="Google AI Pro" 自动带出 Pro 档位）
  const accAlicePro = {
    key: 'login|google|alice-pro@example.invalid|',
    provider: 'google',
    kind: 'login',
    label: 'alice-pro@example.invalid',
    plan_tier: 'Google AI Pro',
  };
  // 同邮箱不同厂商：alice-fam@example.invalid 在 OpenAI Codex 上的登录账号
  const accAliceOpenAISameEmail = {
    key: 'login|openai|alice-fam@example.invalid|',
    provider: 'openai',
    kind: 'login',
    label: 'alice-fam@example.invalid',
    plan_tier: 'plus',
  };
  const accBobGoogle = {
    key: 'login|google|bob-fam@example.invalid|',
    provider: 'google',
    kind: 'login',
    label: 'bob-fam@example.invalid',
    plan_tier: 'Google AI Ultra',
  };
  const accSharedGoogle = {
    key: 'login|google|shared-seat@example.invalid|',
    provider: 'google',
    kind: 'login',
    label: 'shared-seat@example.invalid',
    plan_tier: 'Google AI Ultra',
  };
  const accSharedClaude = {
    key: 'login|anthropic|shared-claude@example.invalid|org-demo',
    provider: 'anthropic',
    kind: 'login',
    label: 'shared-claude@example.invalid',
    plan_tier: 'max',
  };
  const accSharedApi = {
    key: 'api|https://shared-api.example.invalid|sk-s-9876fedc',
    provider: 'openai',
    kind: 'api',
    label: 'https://shared-api.example.invalid sk-s-9876fedc',
  };
  const accAlicePrivateApi = {
    key: 'api|https://private-api.example.invalid|sk-p-a1b2c3d4',
    provider: 'openai',
    kind: 'api',
    label: 'https://private-api.example.invalid sk-p-a1b2c3d4',
  };
  // 同邮箱不同工作空间，用于验证页面区分显示
  const accAliceOrgAlpha = {
    key: 'login|anthropic|alice-work@example.invalid|org-alpha',
    provider: 'anthropic',
    kind: 'login',
    label: 'alice-work@example.invalid',
    plan_tier: 'pro',
  };
  const accAliceOrgBeta = {
    key: 'login|anthropic|alice-work@example.invalid|org-beta',
    provider: 'anthropic',
    kind: 'login',
    label: 'alice-work@example.invalid',
    // 模糊的 team 观测，用于演示“未设置档位不显示美元参考值”及账号页手动区分提示
    plan_tier: 'team',
  };

  // 5 个已结束的 gemini_5h 周期（在 now - 100h ~ now - 15h 区间，早于 joined_at，均落入 7d 前移后的 valid_from 之内）
  // 每个周期 used_fraction = 0.50，且三成员合计 ~$25.00（仅含已定价 gemini-2.5-pro），使 K 校准稳定得到 ~$0.50 / 1%
  const endedGeminiResetOffsetsHours = [95, 75, 55, 35, 15];
  const aliceWsEvents = [];
  const bobWinEvents = [];
  const carolMacEvents = [];
  const aliceObs = [];
  const bobObs = [];
  const carolObs = [];

  for (let i = 0; i < endedGeminiResetOffsetsHours.length; i++) {
    const resetAt = now - endedGeminiResetOffsetsHours[i] * hour;
    const evBase = resetAt - 3 * hour;

    // Alice: input 160k ($0.20) + output 1,230k ($12.30) = $12.50
    aliceWsEvents.push(
      makeEvent({
        id: `evt-alice-g5h-ended-${i}`,
        ts: evBase,
        client: 'antigravity-cli',
        accountRef: accAliceGoogle.key,
        confidence: 'exact',
        model: 'gemini-2.5-pro',
        input: 160_000,
        cacheRead: 0,
        output: 1_230_000,
        reasoning: 12_000,
      }),
    );
    // Bob: input 160k ($0.20) + output 980k ($9.80) = $10.00
    bobWinEvents.push(
      makeEvent({
        id: `evt-bob-g5h-ended-${i}`,
        ts: evBase + 25 * min,
        client: 'antigravity-cli',
        accountRef: accBobGoogle.key,
        confidence: 'exact',
        model: 'gemini-2.5-pro',
        input: 160_000,
        cacheRead: 0,
        output: 980_000,
        reasoning: 8_000,
      }),
    );
    // Carol: input 160k ($0.20) + output 230k ($2.30) = $2.50
    carolMacEvents.push(
      makeEvent({
        id: `evt-carol-g5h-ended-${i}`,
        ts: evBase + 50 * min,
        client: 'antigravity-cli',
        accountRef: accSharedGoogle.key,
        confidence: 'exact',
        model: 'gemini-2.5-pro',
        input: 160_000,
        cacheRead: 0,
        output: 230_000,
        reasoning: 3_000,
      }),
    );

    aliceObs.push({
      account_ref: accAliceGoogle.key,
      quota_pool: 'gemini-5h',
      used_fraction: 0.5,
      reset_at: resetAt,
      window_minutes: 300,
      observed_at: resetAt - 10 * min,
      clock_offset: 0,
      client: 'antigravity-cli',
      plan_tier: 'Google AI Ultra',
    });
  }

  // 当前进行中 gemini_5h 周期（reset_at = now + 2h，starts_at = now - 3h）
  // - 观测：now-120m (20%) -> now-55m (50%) 期间无事件 => 触发可疑区间；now-3m (76%)
  // - 应有 ~$38.00，已上报 ~$19.00 => 触发明显估算缺口（~50%）
  // - Bob 同时使用 accBobGoogle 和 accSharedGoogle => 展开行可见 2 个账号
  // - 包含未定价模型（gemini-experimental-synth）、未匹配模型（custom-synth-router）、空模型（"" -> 未知模型）
  const activeGeminiReset = now + 2 * hour;
  aliceObs.push(
    {
      account_ref: accAliceGoogle.key,
      quota_pool: 'gemini-5h',
      used_fraction: 0.2,
      reset_at: activeGeminiReset,
      window_minutes: 300,
      observed_at: now - 120 * min,
      clock_offset: 0,
      client: 'antigravity-cli',
      plan_tier: 'Google AI Ultra',
    },
    {
      account_ref: accAliceGoogle.key,
      quota_pool: 'gemini-5h',
      used_fraction: 0.5,
      reset_at: activeGeminiReset,
      window_minutes: 300,
      observed_at: now - 55 * min,
      clock_offset: 0,
      client: 'antigravity-cli',
      plan_tier: 'Google AI Ultra',
    },
    {
      account_ref: accAliceGoogle.key,
      quota_pool: 'gemini-5h',
      used_fraction: 0.76,
      reset_at: activeGeminiReset,
      window_minutes: 300,
      observed_at: now - 3 * min,
      clock_offset: 0,
      client: 'antigravity-cli',
      plan_tier: 'Google AI Ultra',
    },
  );
  bobObs.push({
    account_ref: accBobGoogle.key,
    quota_pool: 'gemini-5h',
    used_fraction: 0.75,
    reset_at: activeGeminiReset,
    window_minutes: 300,
    observed_at: now - 4 * min,
    clock_offset: 0,
    client: 'antigravity-cli',
    plan_tier: 'ultra',
  });

  // 活跃 gemini_5h 事件（全部避开 [now-135m, now-53m]，确保可疑区间干净触发）
  aliceWsEvents.push(
    // Alice $9.00
    makeEvent({
      id: 'evt-alice-g5h-cur-1',
      ts: now - 160 * min,
      client: 'antigravity-cli',
      accountRef: accAliceGoogle.key,
      confidence: 'exact',
      model: 'gemini-2.5-pro',
      input: 160_000,
      output: 880_000,
      reasoning: 9_000,
    }),
    // 空模型事件（""），前端展示为「未知模型」
    makeEvent({
      id: 'evt-alice-g5h-cur-empty-model',
      ts: now - 8 * min,
      client: 'antigravity-cli',
      accountRef: accAliceGoogle.key,
      confidence: 'exact',
      model: '',
      input: 18_000,
      cacheRead: 42_000,
      output: 4_200,
    }),
  );

  bobWinEvents.push(
    // Bob 账号 1：$5.00
    makeEvent({
      id: 'evt-bob-g5h-cur-1',
      ts: now - 26 * min,
      client: 'antigravity-cli',
      accountRef: accBobGoogle.key,
      confidence: 'exact',
      model: 'gemini-2.5-pro',
      input: 160_000,
      output: 480_000,
      reasoning: 4_500,
    }),
    // Bob 账号 2（共用席位）：$3.00 -> 点击 Bob 可展开双账号
    makeEvent({
      id: 'evt-bob-g5h-cur-2',
      ts: now - 20 * min,
      client: 'antigravity-cli',
      accountRef: accSharedGoogle.key,
      confidence: 'exact',
      model: 'gemini-2.5-pro',
      input: 160_000,
      output: 280_000,
      reasoning: 2_800,
    }),
    // 未定价但匹配 Gemini 池的模型
    makeEvent({
      id: 'evt-bob-g5h-cur-unpriced',
      ts: now - 12 * min,
      client: 'antigravity-cli',
      accountRef: accBobGoogle.key,
      confidence: 'exact',
      model: 'gemini-experimental-synth',
      input: 32_000,
      cacheRead: 85_000,
      output: 9_400,
    }),
  );

  carolMacEvents.push(
    // Carol：$2.00
    makeEvent({
      id: 'evt-carol-g5h-cur-1',
      ts: now - 16 * min,
      client: 'antigravity-cli',
      accountRef: accSharedGoogle.key,
      confidence: 'exact',
      model: 'gemini-2.5-pro',
      input: 160_000,
      output: 180_000,
      reasoning: 1_900,
    }),
    // 未匹配任何已知池的模型
    makeEvent({
      id: 'evt-carol-g5h-cur-unmatched',
      ts: now - 10 * min,
      client: 'antigravity-cli',
      accountRef: accSharedGoogle.key,
      confidence: 'exact',
      model: 'custom-synth-router',
      input: 24_000,
      cacheRead: 40_000,
      output: 6_500,
    }),
  );

  // Google 家庭组 gemini_7d 冲突：Alice 与 Bob 持续 >30 分钟上报相差 4 小时的 reset_at
  const gemini7dResetAlice = now + 1 * day;
  const gemini7dResetBob = now + 1 * day + 4 * hour;
  aliceObs.push(
    {
      account_ref: accAliceGoogle.key,
      quota_pool: 'gemini-weekly',
      used_fraction: 0.52,
      reset_at: gemini7dResetAlice,
      window_minutes: 10080,
      observed_at: now - 50 * min,
      clock_offset: 0,
      client: 'antigravity-cli',
      plan_tier: 'Google AI Ultra',
    },
    {
      account_ref: accAliceGoogle.key,
      quota_pool: 'gemini-weekly',
      used_fraction: 0.55,
      reset_at: gemini7dResetAlice,
      window_minutes: 10080,
      observed_at: now - 5 * min,
      clock_offset: 0,
      client: 'antigravity-cli',
      plan_tier: 'Google AI Ultra',
    },
  );
  bobObs.push(
    {
      account_ref: accBobGoogle.key,
      quota_pool: 'gemini-weekly',
      used_fraction: 0.44,
      reset_at: gemini7dResetBob,
      window_minutes: 10080,
      observed_at: now - 48 * min,
      clock_offset: 0,
      client: 'antigravity-cli',
      plan_tier: 'Google AI Ultra',
    },
    {
      account_ref: accBobGoogle.key,
      quota_pool: 'gemini-weekly',
      used_fraction: 0.46,
      reset_at: gemini7dResetBob,
      window_minutes: 10080,
      observed_at: now - 4 * min,
      clock_offset: 0,
      client: 'antigravity-cli',
      plan_tier: 'Google AI Ultra',
    },
    // 让 Bob 共享 accSharedGoogle 时也能按 7d 周期前移起点，在活跃周期展开 Bob 时可见双账号
    {
      account_ref: accSharedGoogle.key,
      quota_pool: 'gemini-weekly',
      used_fraction: 0.54,
      reset_at: gemini7dResetAlice,
      window_minutes: 10080,
      observed_at: now - 14 * min,
      clock_offset: 0,
      client: 'antigravity-cli',
      plan_tier: 'Google AI Ultra',
    },
  );
  carolObs.push({
    account_ref: accSharedGoogle.key,
    quota_pool: 'gemini-weekly',
    used_fraction: 0.54,
    reset_at: gemini7dResetAlice,
    window_minutes: 10080,
    observed_at: now - 12 * min,
    clock_offset: 0,
    client: 'antigravity-cli',
    plan_tier: 'ultra',
  });

  // 共登 Claude 账号 five_hour：
  // - 2 个已结束周期 => K 样本不足（2/5）
  // - 1 个当前进行中周期 => 在 now - 35m 达到 99.6%，后续事件计入耗尽后用量（post_exhaustion）
  for (let i = 0; i < 2; i++) {
    const resetAt = now - (40 - i * 20) * hour;
    aliceObs.push({
      account_ref: accSharedClaude.key,
      quota_pool: 'five_hour',
      used_fraction: 0.65,
      reset_at: resetAt,
      window_minutes: 300,
      observed_at: resetAt - 10 * min,
      clock_offset: 0,
      client: 'claude-code',
      plan_tier: 'max',
    });
    aliceWsEvents.push(
      makeEvent({
        id: `evt-alice-claude-ended-${i}`,
        ts: resetAt - 2 * hour,
        client: 'claude-code',
        accountRef: accSharedClaude.key,
        confidence: 'exact',
        model: 'claude-sonnet-4-5',
        input: 95_000,
        cacheRead: 520_000,
        cacheWrite5m: 38_000,
        output: 42_000,
      }),
    );
    bobWinEvents.push(
      makeEvent({
        id: `evt-bob-claude-ended-${i}`,
        ts: resetAt - 90 * min,
        client: 'claude-code',
        accountRef: accSharedClaude.key,
        confidence: 'exact',
        model: 'claude-sonnet-4-5',
        input: 72_000,
        cacheRead: 360_000,
        cacheWrite5m: 24_000,
        output: 31_000,
      }),
    );
  }

  const activeClaudeReset = now + 1 * hour;
  aliceObs.push(
    {
      account_ref: accSharedClaude.key,
      quota_pool: 'five_hour',
      used_fraction: 0.82,
      reset_at: activeClaudeReset,
      window_minutes: 300,
      observed_at: now - 100 * min,
      clock_offset: 0,
      client: 'claude-code',
      plan_tier: 'max',
    },
    {
      account_ref: accSharedClaude.key,
      quota_pool: 'five_hour',
      used_fraction: 0.996,
      reset_at: activeClaudeReset,
      window_minutes: 300,
      observed_at: now - 35 * min,
      clock_offset: 0,
      client: 'claude-code',
      plan_tier: 'max',
    },
    {
      account_ref: accSharedClaude.key,
      quota_pool: 'five_hour',
      used_fraction: 1.0,
      reset_at: activeClaudeReset,
      window_minutes: 300,
      observed_at: now - 5 * min,
      clock_offset: 0,
      client: 'claude-code',
      plan_tier: 'max',
    },
    // seven_day 观测，确保共享起点前移到 now - 6d
    {
      account_ref: accSharedClaude.key,
      quota_pool: 'seven_day',
      used_fraction: 0.43,
      reset_at: now + 1 * day,
      window_minutes: 10080,
      observed_at: now - 5 * min,
      clock_offset: 0,
      client: 'claude-code',
      plan_tier: 'max',
    },
  );
  bobObs.push({
    account_ref: accSharedClaude.key,
    quota_pool: 'seven_day',
    used_fraction: 0.43,
    reset_at: now + 1 * day,
    window_minutes: 10080,
    observed_at: now - 5 * min,
    clock_offset: 0,
    client: 'claude-code',
    plan_tier: 'max',
  });

  // Claude 活跃周期：耗尽前 + 耗尽后用量
  aliceWsEvents.push(
    makeEvent({
      id: 'evt-alice-claude-cur-pre',
      ts: now - 120 * min,
      client: 'claude-code',
      accountRef: accSharedClaude.key,
      confidence: 'exact',
      model: 'claude-sonnet-4-5',
      input: 110_000,
      cacheRead: 640_000,
      cacheWrite5m: 44_000,
      output: 48_000,
    }),
    makeEvent({
      id: 'evt-alice-claude-cur-post',
      ts: now - 18 * min,
      client: 'claude-code',
      accountRef: accSharedClaude.key,
      confidence: 'exact',
      model: 'claude-sonnet-4-5',
      input: 42_000,
      cacheRead: 220_000,
      output: 19_500,
    }),
  );
  bobWinEvents.push(
    makeEvent({
      id: 'evt-bob-claude-cur-pre',
      ts: now - 90 * min,
      client: 'claude-code',
      accountRef: accSharedClaude.key,
      confidence: 'exact',
      model: 'claude-opus-4-6',
      input: 68_000,
      cacheRead: 410_000,
      cacheWrite5m: 26_000,
      output: 28_000,
    }),
    makeEvent({
      id: 'evt-bob-claude-cur-post',
      ts: now - 10 * min,
      client: 'claude-code',
      accountRef: accSharedClaude.key,
      confidence: 'exact',
      model: 'claude-sonnet-4-5',
      input: 29_000,
      cacheRead: 130_000,
      output: 12_400,
    }),
  );

  // 同邮箱双厂商：Alice 的 OpenAI Codex 登录账号（与 accAliceGoogle 共用 alice-fam@example.invalid）
  aliceWsEvents.push(
    makeEvent({
      id: 'evt-alice-openai-same-email-1',
      ts: now - 45 * min,
      client: 'codex',
      accountRef: accAliceOpenAISameEmail.key,
      confidence: 'exact',
      model: 'gpt-5.2-codex',
      input: 88_000,
      cacheRead: 240_000,
      output: 24_500,
      reasoning: 6_800,
    }),
    makeEvent({
      id: 'evt-alice-openai-same-email-2',
      ts: now - 15 * min,
      client: 'codex',
      accountRef: accAliceOpenAISameEmail.key,
      confidence: 'exact',
      model: 'gpt-5.2-codex',
      input: 52_000,
      cacheRead: 165_000,
      output: 16_200,
      reasoning: 4_100,
    }),
  );
  aliceObs.push(
    {
      account_ref: accAliceOpenAISameEmail.key,
      quota_pool: 'codex-5h',
      used_fraction: 0.34,
      reset_at: now + 3 * hour,
      window_minutes: 300,
      observed_at: now - 12 * min,
      clock_offset: 0,
      client: 'codex',
      plan_tier: 'plus',
    },
    {
      account_ref: accAliceOpenAISameEmail.key,
      quota_pool: 'codex-weekly',
      used_fraction: 0.22,
      reset_at: now + 4 * day,
      window_minutes: 10080,
      observed_at: now - 12 * min,
      clock_offset: 0,
      client: 'codex',
      plan_tier: 'plus',
    },
  );

  // Antigravity Ultra 20x 家庭组第三方模型池（3p-weekly）：
  // 40% 已用（参考已用约 $20 / 总额约 $50），tokshare 统计到 ~$24 => 覆盖率 ~120%（演示 >100% 如实展示与提示）
  aliceObs.push({
    account_ref: accAliceGoogle.key,
    quota_pool: '3p-weekly',
    used_fraction: 0.4,
    reset_at: gemini7dResetAlice,
    window_minutes: 10080,
    observed_at: now - 6 * min,
    clock_offset: 0,
    client: 'antigravity-cli',
    plan_tier: 'Google AI Ultra',
  });
  aliceWsEvents.push(
    makeEvent({
      id: 'evt-alice-3p-weekly-1',
      ts: now - 5 * hour,
      client: 'antigravity-cli',
      accountRef: accAliceGoogle.key,
      confidence: 'exact',
      model: 'claude-opus-5-5',
      // 1M input ($4) + 1M output ($20) = $24.00 => 120% of $20
      input: 1_000_000,
      cacheRead: 0,
      output: 1_000_000,
    }),
  );

  // Alice 个人私有 Antigravity Pro 账号（不共享）：
  // - gemini-5h：50% 已用（参考 $15 / $30），统计 ~$13.20 => ~88% 正常覆盖率
  // - gemini-weekly：2% 已用（参考 $2.4 / $120）=> <3% 隐藏覆盖率避免噪声
  aliceObs.push(
    {
      account_ref: accAlicePro.key,
      quota_pool: 'gemini-5h',
      used_fraction: 0.5,
      reset_at: now + 3 * hour,
      window_minutes: 300,
      observed_at: now - 8 * min,
      clock_offset: 0,
      client: 'antigravity-cli',
      plan_tier: 'Google AI Pro',
    },
    {
      account_ref: accAlicePro.key,
      quota_pool: 'gemini-weekly',
      used_fraction: 0.02,
      reset_at: now + 5 * day,
      window_minutes: 10080,
      observed_at: now - 8 * min,
      clock_offset: 0,
      client: 'antigravity-cli',
      plan_tier: 'Google AI Pro',
    },
  );
  aliceWsEvents.push(
    makeEvent({
      id: 'evt-alice-pro-g5h-1',
      ts: now - 35 * min,
      client: 'antigravity-cli',
      accountRef: accAlicePro.key,
      confidence: 'exact',
      model: 'gemini-2.5-pro',
      // 160k input ($0.20) + 1.3M output ($13.00) = $13.20 => 88% of $15
      input: 160_000,
      cacheRead: 0,
      output: 1_300_000,
    }),
  );

  // Alice 个人私有 API 账号 + 同邮箱双工作空间账号用量（不共享）
  for (let d = 3; d >= 0; d--) {
    aliceWsEvents.push(
      makeEvent({
        id: `evt-alice-priv-api-${d}`,
        ts: now - d * day - 4 * hour,
        client: 'codex',
        accountRef: accAlicePrivateApi.key,
        confidence: 'exact',
        model: 'gpt-5.2-codex',
        input: 38_000 + d * 4_000,
        cacheRead: 95_000,
        output: 13_500,
        reasoning: 4_200,
      }),
    );
  }
  aliceWsEvents.push(
    makeEvent({
      id: 'evt-alice-org-alpha-1',
      ts: now - 7 * hour,
      client: 'claude-code',
      accountRef: accAliceOrgAlpha.key,
      confidence: 'exact',
      model: 'claude-sonnet-4-5',
      input: 26_000,
      cacheRead: 140_000,
      output: 9_800,
    }),
    makeEvent({
      id: 'evt-alice-org-beta-1',
      ts: now - 6 * hour,
      client: 'claude-code',
      accountRef: accAliceOrgBeta.key,
      confidence: 'exact',
      model: 'claude-opus-4-6',
      input: 19_000,
      cacheRead: 120_000,
      output: 7_400,
    }),
  );
  // 为模糊 team 账号补一条 seven_day 观测，验证个人周期页无档位时不显示参考美元
  aliceObs.push({
    account_ref: accAliceOrgBeta.key,
    quota_pool: 'seven_day',
    used_fraction: 0.18,
    reset_at: now + 3 * day,
    window_minutes: 10080,
    observed_at: now - 15 * min,
    clock_offset: 0,
    client: 'claude-code',
    plan_tier: 'team',
  });

  // 3. 先上报主机、账号、历史事件与 7d 观测（让随后的 share 自动前移起点到 now - 6d）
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
      accounts: [
        accAliceGoogle,
        accAlicePro,
        accAliceOpenAISameEmail,
        accSharedClaude,
        accSharedApi,
        accAlicePrivateApi,
        accAliceOrgAlpha,
        accAliceOrgBeta,
      ],
      events: aliceWsEvents,
      observations: aliceObs,
    },
  });

  // Alice 主机 2（darwin/arm64，含未知账号事件 + 时钟偏差提示 + 解析错误计数）
  await req('POST', '/api/v1/ingest', {
    bearer: alice.key,
    body: {
      protocol: 1,
      sent_at: now + 180_000,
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
      ],
    },
  });

  // Bob 主机（windows/amd64）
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
      accounts: [accBobGoogle, accSharedGoogle, accSharedClaude, accSharedApi],
      events: bobWinEvents,
      observations: bobObs,
    },
  });

  // Carol 主机（darwin/arm64）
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
      events: carolMacEvents,
      observations: carolObs,
    },
  });

  // 4. 成员加入拼车池
  await req('POST', '/api/v1/me/pools', {
    bearer: bob.key,
    body: { pool_key: pool.key, nickname: 'Bob' },
  });
  await req('POST', '/api/v1/me/pools', {
    bearer: carol.key,
    body: { pool_key: pool.key, nickname: 'Carol' },
  });

  // 5. 各自共享拼车账号（Alice 共享 Google/OpenAI 同邮箱双厂商账号、共登 Claude 与共享 API；保留私有 API 与双工作空间账号不共享）
  const aliceShareKeys = new Set([
    accAliceGoogle.key,
    accAliceOpenAISameEmail.key,
    accSharedClaude.key,
    accSharedApi.key,
  ]);
  const aliceAccs = (await req('GET', '/api/v1/me/accounts', { bearer: alice.key })).json.accounts;
  for (const acc of aliceAccs) {
    if (acc.key === accAliceGoogle.key) {
      // Alice 手动将 Google AI Ultra 账号设置为 Ultra 20x（观测无法区分 5x/20x）
      await req('PATCH', `/api/v1/me/accounts/${acc.id}`, {
        bearer: alice.key,
        body: { quota_tier: 'antigravity-ultra-20x' },
      });
    }
    if (aliceShareKeys.has(acc.key)) {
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

  // 6. API 账号的共享起点为创建时刻，短暂等待后补报两条共享 API 事件，用于展示「自然窗口 / 非官方周期」
  await new Promise((resolve) => setTimeout(resolve, 60));
  const afterShareTs = Date.now();
  await req('POST', '/api/v1/ingest', {
    bearer: alice.key,
    body: {
      protocol: 1,
      sent_at: afterShareTs,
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
      accounts: [accSharedApi],
      events: [
        makeEvent({
          id: 'evt-alice-shared-api-1',
          ts: afterShareTs,
          client: 'codex',
          accountRef: accSharedApi.key,
          confidence: 'exact',
          model: 'gpt-5.2-codex',
          input: 120_000,
          cacheRead: 260_000,
          output: 46_000,
          reasoning: 11_000,
        }),
      ],
    },
  });
  await req('POST', '/api/v1/ingest', {
    bearer: bob.key,
    body: {
      protocol: 1,
      sent_at: afterShareTs,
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
      accounts: [accSharedApi],
      events: [
        makeEvent({
          id: 'evt-bob-shared-api-1',
          ts: afterShareTs,
          client: 'codex',
          accountRef: accSharedApi.key,
          confidence: 'exact',
          model: 'gpt-5.2-codex',
          input: 85_000,
          cacheRead: 190_000,
          output: 31_000,
          reasoning: 7_500,
        }),
      ],
    },
  });

  // 7. 池管理员将 3 个 Google 登录账号合并为“Google 家庭组（混合）”
  await req('POST', `/api/v1/pools/${encodeURIComponent(pool.id)}/admin/quota-groups/merge`, {
    bearer: alice.key,
    body: {
      name: 'Google 家庭组',
      account_keys: [accAliceGoogle.key, accBobGoogle.key, accSharedGoogle.key],
      effective_at: 0,
    },
  });

  // 8. 若提供了站点管理员密码，则写入合成站点价格覆盖规则（用于展示「站点覆盖」与「内置官方价」对照）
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
          provider: 'anthropic',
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
          note: '演示站点覆盖价',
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
        alice: { username: 'alice', password: 'alice-demo-pass', key: aliceKey.key_formatted },
        bob: { id: bob.id, key: bob.key_formatted },
        carol: { id: carol.id, key: carol.key_formatted },
        pool: {
          id: pool.id,
          name: pool.name,
          key: pool.key_formatted,
          invite_path: pool.invite_path,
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
