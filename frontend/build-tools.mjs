import { spawnSync } from 'node:child_process';
import { fileURLToPath } from 'node:url';
import { dirname, join } from 'node:path';

export const root = fileURLToPath(new URL('../', import.meta.url));
export const release = join(root, 'release');
export const web = join(root, 'web', 'dist');
const npmExec = process.env.npm_execpath;
const nodeModules = join(root, 'node_modules');

export function serverOrigin() {
  const configured = process.env.CHAT_SERVER_URL;
  let url;
  try { url = new URL(configured); } catch { throw new Error('Укажите CHAT_SERVER_URL с адресом HTTPS-сервера.'); }
  if (url.protocol !== 'https:' || url.pathname !== '/' || url.search || url.hash || url.username || url.password)
    throw new Error('CHAT_SERVER_URL должен содержать один HTTPS origin, без пути и параметров.');
  return url.origin;
}
export function run(command, args, options = {}) {
  const result = spawnSync(command, args, { stdio: 'inherit', cwd: root, ...options });
  if (result.error) throw result.error;
  if (result.status !== 0) throw new Error(command + ' завершился с кодом ' + result.status);
}
export function buildWeb(origin) {
  const options = { env: { ...process.env, VITE_CHAT_SERVER: origin } };
  if (npmExec) run(process.execPath, [npmExec, 'run', 'build:web'], options);
  else run(process.execPath, [join(nodeModules, 'vite', 'bin', 'vite.js'), 'build', '--config', 'web/vite.config.ts'], options);
}
export function cap(args, options) {
  run(process.execPath, [join(nodeModules, '@capacitor', 'cli', 'bin', 'capacitor'), ...args], options);
}
export { dirname, join };
