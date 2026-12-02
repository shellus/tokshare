import { describe, expect, it } from 'vitest';
import {
  AGENT_INSTALL_DOC_URL,
  buildAgentInstallPrompt,
  buildDirectBinaryInstallCommand,
  buildOneLineInstallCommand,
  detectDefaultOs,
} from './installCmd';

describe('install command generation aligned with scripts/install.sh & install.ps1', () => {
  const server = 'https://tokshare.example.invalid/';

  it('generates Unix curl | sh command without duplicating the install subcommand', () => {
    const personal = buildOneLineInstallCommand({
      os: 'unix',
      mode: 'personal',
      serverUrl: server,
      personalKey: 'ABCD-1234-EFGH',
    });
    expect(personal).toBe(
      'curl -fsSL https://tokshare.example.invalid/download/install.sh | sh -s -- --server https://tokshare.example.invalid --key ABCD-1234-EFGH',
    );
    expect(personal).not.toContain('sh -s -- install');

    const inviteNew = buildOneLineInstallCommand({
      os: 'unix',
      mode: 'invite_new',
      serverUrl: server,
      poolKey: 'WXYZ-5678-MNPR',
      nickname: 'Alice Dev',
    });
    expect(inviteNew).toBe(
      "curl -fsSL https://tokshare.example.invalid/download/install.sh | sh -s -- --server https://tokshare.example.invalid --pool WXYZ-5678-MNPR --name 'Alice Dev'",
    );

    const inviteExisting = buildOneLineInstallCommand({
      os: 'unix',
      mode: 'invite_existing',
      serverUrl: server,
      personalKey: 'ABCD-1234-EFGH',
      poolKey: 'WXYZ-5678-MNPR',
      nickname: 'Alice',
    });
    expect(inviteExisting).toBe(
      'curl -fsSL https://tokshare.example.invalid/download/install.sh | sh -s -- --server https://tokshare.example.invalid --key ABCD-1234-EFGH --pool WXYZ-5678-MNPR --name Alice',
    );
  });

  it('generates Windows PowerShell scriptblock invocation matching install.ps1 params', () => {
    const personal = buildOneLineInstallCommand({
      os: 'windows',
      mode: 'personal',
      serverUrl: server,
      personalKey: 'ABCD-1234-EFGH',
    });
    expect(personal).toBe(
      '& ([scriptblock]::Create((irm https://tokshare.example.invalid/download/install.ps1))) -Server https://tokshare.example.invalid -Key ABCD-1234-EFGH',
    );
    expect(personal).not.toContain('| iex;');

    const inviteNew = buildOneLineInstallCommand({
      os: 'windows',
      mode: 'invite_new',
      serverUrl: server,
      poolKey: 'WXYZ-5678-MNPR',
      nickname: "Bob's PC",
    });
    expect(inviteNew).toBe(
      "& ([scriptblock]::Create((irm https://tokshare.example.invalid/download/install.ps1))) -Server https://tokshare.example.invalid -Pool WXYZ-5678-MNPR -Name 'Bob''s PC'",
    );

    const inviteExisting = buildOneLineInstallCommand({
      os: 'windows',
      mode: 'invite_existing',
      serverUrl: server,
      personalKey: 'ABCD-1234-EFGH',
      poolKey: 'WXYZ-5678-MNPR',
      nickname: 'Bob',
    });
    expect(inviteExisting).toBe(
      '& ([scriptblock]::Create((irm https://tokshare.example.invalid/download/install.ps1))) -Server https://tokshare.example.invalid -Key ABCD-1234-EFGH -Pool WXYZ-5678-MNPR -Name Bob',
    );
  });

  it('generates direct binary tokshare install command with exact CLI flags', () => {
    const cmd = buildDirectBinaryInstallCommand({
      os: 'unix',
      mode: 'invite_existing',
      serverUrl: server,
      personalKey: 'ABCD-1234-EFGH',
      poolKey: 'WXYZ-5678-MNPR',
      nickname: 'Carol',
    });
    expect(cmd).toBe(
      'tokshare install --server https://tokshare.example.invalid --key ABCD-1234-EFGH --pool WXYZ-5678-MNPR --name Carol',
    );
  });

  it('generates the one-sentence agent prompt with only the parameters each mode needs', () => {
    const base = { os: 'unix' as const, serverUrl: server };
    expect(buildAgentInstallPrompt({ ...base, mode: 'personal', personalKey: 'ABCD-1234-EFGH' })).toBe(
      `按 ${AGENT_INSTALL_DOC_URL} 在本机安装 tokshare 客户端：服务器 https://tokshare.example.invalid，个人 KEY ABCD-1234-EFGH。`,
    );
    expect(
      buildAgentInstallPrompt({ ...base, mode: 'invite_new', poolKey: 'WXYZ-5678-MNPR', nickname: 'Alice' }),
    ).toBe(
      `按 ${AGENT_INSTALL_DOC_URL} 在本机安装 tokshare 客户端：服务器 https://tokshare.example.invalid，拼车 KEY WXYZ-5678-MNPR，昵称 Alice。`,
    );
    const existing = buildAgentInstallPrompt({ ...base, mode: 'invite_existing' });
    expect(existing).toContain('个人 KEY <你的个人KEY>，拼车 KEY <拼车KEY>，昵称 <池内昵称>');
  });

  it('detects default OS from navigator hints (Windows vs macOS/Linux)', () => {
    expect(detectDefaultOs({ platform: 'Win32', userAgent: 'Mozilla/5.0 (Windows NT 10.0)' })).toBe('windows');
    expect(detectDefaultOs({ userAgentData: { platform: 'Windows' } })).toBe('windows');
    expect(detectDefaultOs({ platform: 'MacIntel', userAgent: 'Mozilla/5.0 (Macintosh)' })).toBe('unix');
    expect(detectDefaultOs({ platform: 'Linux x86_64', userAgent: 'Mozilla/5.0 (X11; Linux x86_64)' })).toBe('unix');
    expect(detectDefaultOs(null)).toBe('unix');
  });
});
