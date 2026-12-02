/**
 * 账号凭据校验，与 docs/plans/v1.1-accounts.md 约定一致：
 * - 用户名：3～32 位字母、数字、_、-、.
 * - 密码：8～72 UTF-8 字节（bcrypt 上限 72 字节）
 */

const USERNAME_RE = /^[a-zA-Z0-9_.-]{3,32}$/;

export function utf8ByteLength(str: string): number {
  return new TextEncoder().encode(str).length;
}

export function validateUsername(raw: string): string | null {
  const trimmed = raw.trim();
  if (!trimmed) {
    return '请输入用户名';
  }
  if (!USERNAME_RE.test(trimmed)) {
    return '用户名须为 3～32 位字母、数字、下划线、连字符或点号';
  }
  return null;
}

export function validatePassword(raw: string): string | null {
  if (!raw) {
    return '请输入密码';
  }
  const bytes = utf8ByteLength(raw);
  if (bytes < 8) {
    return '密码长度不能少于 8 个字节';
  }
  if (bytes > 72) {
    return '密码长度不能超过 72 个字节（bcrypt 上限）';
  }
  return null;
}
