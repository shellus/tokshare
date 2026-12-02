import { describe, expect, it } from 'vitest';
import { utf8ByteLength, validatePassword, validateUsername } from './validation';

describe('v1.1 credential validation', () => {
  it('validates usernames matching 3..32 chars of [a-zA-Z0-9_.-]', () => {
    expect(validateUsername('alice')).toBeNull();
    expect(validateUsername('a_b-c.123')).toBeNull();
    expect(validateUsername('a'.repeat(32))).toBeNull();

    expect(validateUsername('')).not.toBeNull();
    expect(validateUsername('ab')).not.toBeNull();
    expect(validateUsername('a'.repeat(33))).not.toBeNull();
    expect(validateUsername('alice bob')).not.toBeNull();
    expect(validateUsername('用户123')).not.toBeNull();
    expect(validateUsername('alice@example')).not.toBeNull();
  });

  it('validates passwords by UTF-8 byte length (8..72 bytes)', () => {
    expect(utf8ByteLength('12345678')).toBe(8);
    expect(validatePassword('12345678')).toBeNull();
    expect(validatePassword('a'.repeat(72))).toBeNull();

    expect(validatePassword('')).not.toBeNull();
    expect(validatePassword('1234567')).not.toBeNull();
    expect(validatePassword('a'.repeat(73))).not.toBeNull();

    // 25 CJK chars = 75 UTF-8 bytes > 72 bcrypt limit
    expect(utf8ByteLength('密码'.repeat(12))).toBe(72);
    expect(validatePassword('密码'.repeat(12))).toBeNull();
    expect(validatePassword('密码'.repeat(12) + '1')).not.toBeNull();
  });
});
