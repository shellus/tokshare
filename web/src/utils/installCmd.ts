export type OsKind = 'unix' | 'windows';
export type InstallMode = 'personal' | 'invite_new' | 'invite_existing';

export interface InstallCommandOptions {
  os: OsKind;
  mode: InstallMode;
  serverUrl: string;
  personalKey?: string;
  poolKey?: string;
  nickname?: string;
}

/**
 * 按浏览器 navigator 信息识别默认操作系统（Windows 返回 'windows'，macOS/Linux 等返回 'unix'）。
 */
export function detectDefaultOs(
  nav: { userAgent?: string; platform?: string; userAgentData?: { platform?: string } } | null | undefined =
    typeof navigator !== 'undefined' ? (navigator as unknown as { userAgent?: string; platform?: string; userAgentData?: { platform?: string } }) : null,
): OsKind {
  if (!nav) return 'unix';
  const hint = `${nav.userAgentData?.platform || ''} ${nav.platform || ''} ${nav.userAgent || ''}`.toLowerCase();
  if (hint.includes('win')) {
    return 'windows';
  }
  return 'unix';
}

function quoteUnixArg(val: string): string {
  if (/^[a-zA-Z0-9._:/<>-]+$/.test(val)) return val;
  return `'${val.replace(/'/g, `'\\''`)}'`;
}

function quotePowerShellArg(val: string): string {
  if (/^[a-zA-Z0-9._:/<>-]+$/.test(val)) return val;
  return `'${val.replace(/'/g, "''")}'`;
}

function normalizeServer(raw: string): string {
  return raw.trim().replace(/\/+$/, '');
}

/**
 * 依据 scripts/install.sh 与 scripts/install.ps1 的真实参数契约生成一行安装命令：
 * - Unix: install.sh 内部自动执行 `exec "$BIN_DIR/tokshare" install "$@"`，因此 `sh -s --` 后直接传 `--server` 等标志，不重复 `install`。
 * - Windows: install.ps1 接收具名参数 `-Server` / `-Key` / `-Pool` / `-Name`，经 `& ([scriptblock]::Create((irm ...)))` 调用。
 */
export function buildOneLineInstallCommand(opts: InstallCommandOptions): string {
  const server = normalizeServer(opts.serverUrl);
  const keyVal = opts.personalKey?.trim() || '<你的个人KEY>';
  const poolVal = opts.poolKey?.trim() || '<拼车KEY>';
  const nickVal = opts.nickname?.trim() || '<池内昵称>';

  if (opts.os === 'windows') {
    const params: string[] = ['-Server', quotePowerShellArg(server)];
    if (opts.mode === 'personal') {
      params.push('-Key', quotePowerShellArg(keyVal));
    } else if (opts.mode === 'invite_new') {
      params.push('-Pool', quotePowerShellArg(poolVal), '-Name', quotePowerShellArg(nickVal));
    } else {
      params.push(
        '-Key',
        quotePowerShellArg(keyVal),
        '-Pool',
        quotePowerShellArg(poolVal),
        '-Name',
        quotePowerShellArg(nickVal),
      );
    }
    return `& ([scriptblock]::Create((irm ${server}/download/install.ps1))) ${params.join(' ')}`;
  }

  const args: string[] = ['--server', server];
  if (opts.mode === 'personal') {
    args.push('--key', keyVal);
  } else if (opts.mode === 'invite_new') {
    args.push('--pool', poolVal, '--name', nickVal);
  } else {
    args.push('--key', keyVal, '--pool', poolVal, '--name', nickVal);
  }

  return `curl -fsSL ${server}/download/install.sh | sh -s -- ${args.map(quoteUnixArg).join(' ')}`;
}

export const GITHUB_REPO_URL = 'https://github.com/shellus/tokshare';
export const AGENT_INSTALL_DOC_URL = `${GITHUB_REPO_URL}/blob/main/docs/agent-install.md`;

/**
 * 生成发给 AI 编码助手的一句话安装指令，参数含义与一行命令一致，执行细节见 docs/agent-install.md。
 */
export function buildAgentInstallPrompt(opts: InstallCommandOptions): string {
  const server = normalizeServer(opts.serverUrl);
  const keyVal = opts.personalKey?.trim() || '<你的个人KEY>';
  const poolVal = opts.poolKey?.trim() || '<拼车KEY>';
  const nickVal = opts.nickname?.trim() || '<池内昵称>';

  const parts = [`服务器 ${server}`];
  if (opts.mode !== 'invite_new') parts.push(`个人 KEY ${keyVal}`);
  if (opts.mode !== 'personal') parts.push(`拼车 KEY ${poolVal}`, `昵称 ${nickVal}`);
  return `按 ${AGENT_INSTALL_DOC_URL} 在本机安装 tokshare 客户端：${parts.join('，')}。`;
}

/**
 * 依据 cmd/tokshare/cmd_install.go 的真实标志生成直接使用 tokshare 二进制的安装命令。
 */
export function buildDirectBinaryInstallCommand(opts: InstallCommandOptions): string {
  const server = normalizeServer(opts.serverUrl);
  const keyVal = opts.personalKey?.trim() || '<你的个人KEY>';
  const poolVal = opts.poolKey?.trim() || '<拼车KEY>';
  const nickVal = opts.nickname?.trim() || '<池内昵称>';
  const quote = opts.os === 'windows' ? quotePowerShellArg : quoteUnixArg;

  const args: string[] = ['--server', server];
  if (opts.mode === 'personal') {
    args.push('--key', keyVal);
  } else if (opts.mode === 'invite_new') {
    args.push('--pool', poolVal, '--name', nickVal);
  } else {
    args.push('--key', keyVal, '--pool', poolVal, '--name', nickVal);
  }

  return `tokshare install ${args.map(quote).join(' ')}`;
}
