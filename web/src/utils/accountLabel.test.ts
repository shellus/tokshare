import { describe, expect, it } from 'vitest';
import {
  buildAccountDisplayMap,
  formatAccountDisplay,
  formatModelName,
  parseAccountKey,
} from './accountLabel';

describe('accountLabel & model display helpers', () => {
  it('never leaks raw internal login| or api| keys', () => {
    const p1 = parseAccountKey('login|google|alice@example.invalid|');
    expect(p1.label).toBe('alice@example.invalid');
    expect(p1.workspace).toBe('');

    const p2 = parseAccountKey('login|anthropic|alice@example.invalid|org-alpha');
    expect(p2.label).toBe('alice@example.invalid');
    expect(p2.workspace).toBe('org-alpha');

    const p3 = parseAccountKey('api|https://api.example.invalid|sk-a-1234abcd');
    expect(p3.label).toBe('https://api.example.invalid sk-a-1234abcd');
  });

  it('disambiguates same-email accounts across different workspaces with suffix', () => {
    const map = buildAccountDisplayMap([
      {
        account_key: 'login|anthropic|alice@example.invalid|org-alpha',
        label: 'alice@example.invalid',
      },
      {
        account_key: 'login|anthropic|alice@example.invalid|org-beta',
        label: 'alice@example.invalid',
      },
      {
        account_key: 'login|google|bob@example.invalid|',
        label: 'bob@example.invalid',
      },
    ]);

    expect(map['login|anthropic|alice@example.invalid|org-alpha']).toBe(
      'alice@example.invalid (org-alpha)',
    );
    expect(map['login|anthropic|alice@example.invalid|org-beta']).toBe(
      'alice@example.invalid (org-beta)',
    );
    // Unique email does not get unnecessary suffix
    expect(map['login|google|bob@example.invalid|']).toBe('bob@example.invalid');
  });

  it('resolves default: prefixed quota group IDs cleanly', () => {
    const map = buildAccountDisplayMap([
      {
        account_key: 'login|google|alice@example.invalid|',
        label: 'alice@example.invalid',
      },
    ]);
    expect(formatAccountDisplay('default:login|google|alice@example.invalid|', map)).toBe(
      'alice@example.invalid',
    );
  });

  it('formats empty model strings as 未知模型', () => {
    expect(formatModelName('')).toBe('未知模型');
    expect(formatModelName('   ')).toBe('未知模型');
    expect(formatModelName('claude-sonnet-4-5')).toBe('claude-sonnet-4-5');
  });
});
