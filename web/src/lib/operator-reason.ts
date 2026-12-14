import type { CurrentUser } from '@/types/auth';

export function operatorLabel(user: CurrentUser | null | undefined): string {
  const nickname = user?.nickname?.trim() ?? '';
  const username = user?.username?.trim() ?? '';
  if (nickname && username && nickname !== username) {
    return `${nickname}/${username}`;
  }
  return nickname || username;
}

export function reasonWithOperator(reason: string, user: CurrentUser | null | undefined): string {
  const operator = operatorLabel(user);
  return operator ? `${reason}（操作人：${operator}）` : reason;
}
