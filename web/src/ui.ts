export const initials = (title: string) =>
  title.trim().split(/\s+/).slice(0, 2).map(word => [...word][0] ?? '').join('').toLocaleUpperCase();
export const time = (stamp: string) =>
  new Intl.DateTimeFormat('ru', { hour: '2-digit', minute: '2-digit' }).format(new Date(stamp));
export const day = (stamp: string) =>
  new Intl.DateTimeFormat('ru', { day: 'numeric', month: 'long', year: new Date(stamp).getFullYear() === new Date().getFullYear() ? undefined : 'numeric' }).format(new Date(stamp));
export const shortDate = (stamp: string) =>
  new Date(stamp).toDateString() === new Date().toDateString() ? time(stamp) : new Intl.DateTimeFormat('ru', { day: 'numeric', month: 'short' }).format(new Date(stamp));
export const color = (id: number) => ['mint', 'sand', 'sky', 'lilac', 'rose'][id % 5];
export const size = (n: number) => n >= 1048576 ? (n / 1048576).toFixed(1) + ' МиБ' : Math.max(1, Math.round(n / 1024)) + ' КиБ';

const inviteTokenPattern = /^[A-Za-z0-9_-]{43}$/;
export function inviteToken(value: string) {
  const text = value.trim();
  if (inviteTokenPattern.test(text)) return text;
  try {
    const url = new URL(text);
    const token = url.hash.slice('#invite='.length);
    if (['https:', 'http:'].includes(url.protocol) && url.pathname === '/' &&
        !url.username && !url.password && !url.search && url.hash.startsWith('#invite=') && inviteTokenPattern.test(token)) {
      return token;
    }
  } catch { /* Invalid invitation input. */ }
  return '';
}
