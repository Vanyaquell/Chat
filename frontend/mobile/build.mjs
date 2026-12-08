import { X509Certificate } from 'node:crypto';
import { isIPv4 } from 'node:net';
import { cp, mkdir, readFile, rm, writeFile } from 'node:fs/promises';
import { root, release, web, join, buildWeb, cap, run, serverOrigin } from '../build-tools.mjs';

const origin = serverOrigin();
const mobile = join(root, 'frontend', 'mobile');
const android = join(mobile, 'android');
const { version } = JSON.parse(await readFile(join(root, 'package.json'), 'utf8'));
const lanCA = process.env.CHAT_ANDROID_LAN_CA;
const gradleArgs = ['assembleDebug', '-PchatVersion=' + version];

if (lanCA) {
  const host = new URL(origin).hostname;
  if (!isIPv4(host) || !/^(?:10\.|192\.168\.|172\.(?:1[6-9]|2\d|3[01])\.)/.test(host)) {
    throw new Error('Для CHAT_ANDROID_LAN_CA требуется частный IPv4-адрес сервера.');
  }
  const certificate = new X509Certificate(await readFile(lanCA));
  if (!certificate.ca || !certificate.verify(certificate.publicKey) ||
      Date.now() < Date.parse(certificate.validFrom) || Date.now() >= Date.parse(certificate.validTo)) {
    throw new Error('Укажите действующий корневой сертификат LAN-сервера.');
  }
  const res = join(android, 'app', 'build', 'generated', 'chatLanRes');
  await Promise.all(['raw', 'xml'].map(dir => mkdir(join(res, dir), { recursive: true })));
  await writeFile(join(res, 'raw', 'chat_lan_ca.pem'), certificate.toString());
  await writeFile(join(res, 'xml', 'chat_lan_network.xml'), `<?xml version="1.0" encoding="utf-8"?>
<network-security-config>
    <domain-config cleartextTrafficPermitted="false">
        <domain includeSubdomains="false">${host}</domain>
        <trust-anchors>
            <certificates src="@raw/chat_lan_ca" />
        </trust-anchors>
    </domain-config>
</network-security-config>
`);
  gradleArgs.push('-PchatLan=true');
}

buildWeb(origin);
const assets = join(mobile, 'www');
await rm(assets, { recursive: true, force: true });
await cp(web, assets, { recursive: true });
cap(['sync', 'android'], { cwd: mobile });
const windows = process.platform === 'win32';
run(windows ? 'cmd.exe' : 'sh', [
  ...(windows ? ['/d', '/c', 'gradlew.bat'] : ['./gradlew']),
  ...gradleArgs
], { cwd: android });
await mkdir(release, { recursive: true });
await cp(join(android, 'app', 'build', 'outputs', 'apk', 'debug', 'app-debug.apk'),
  join(release, 'Chat-' + version + (lanCA ? '-android-lan.apk' : '-android.apk')));
