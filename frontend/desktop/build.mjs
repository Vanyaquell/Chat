import { build, Platform, Arch } from 'electron-builder';
import { cp, mkdir, readFile, rm, writeFile } from 'node:fs/promises';
import { root, release, web, join, buildWeb, serverOrigin } from '../build-tools.mjs';

const origin = serverOrigin();
buildWeb(origin);
const stage = join(root, '.local', 'desktop-app');
await mkdir(stage, { recursive: true });
const { version } = JSON.parse(await readFile(join(root, 'package.json'), 'utf8'));
const assets = join(stage, 'web');
await rm(assets, { recursive: true, force: true });
await cp(web, assets, { recursive: true });
for (const name of ['main.cjs', 'preload.cjs']) await cp(join(root, 'frontend', 'desktop', name), join(stage, name));
await writeFile(join(stage, 'package.json'), JSON.stringify({
  name: 'chat-messenger', productName: 'Чат', version, main: 'main.cjs',
  description: 'Мессенджер для личных диалогов и закрытых групп',
  author: 'Chat', serviceOrigin: origin
}));
await build({
  projectDir: stage,
  targets: Platform.WINDOWS.createTarget(['nsis'], Arch.x64),
  config: {
    appId: 'local.chat.messenger',
    electronVersion: '45.6.1',
    directories: { output: release },
    files: ['main.cjs', 'preload.cjs', 'web/**/*'],
    win: { signAndEditExecutable: false },
    nsis: {
      oneClick: true, perMachine: false, createDesktopShortcut: false,
      createStartMenuShortcut: true, shortcutName: 'Чат',
      artifactName: 'Chat-${version}-windows-${arch}.exe'
    }
  }
});
