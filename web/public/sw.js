const cacheName = 'chat-shell-0.2.7';
self.addEventListener('install', event => event.waitUntil((async () => {
  const page = await fetch('/', { cache: 'reload' });
  if (!page.ok) throw new Error('недоступна сборка');
  const html = await page.clone().text();
  const assets = [...html.matchAll(/(?:src|href)="(\.\/assets\/[^"]+)"/g)].map(match => new URL(match[1], self.location.origin + '/').href);
  const cache = await caches.open(cacheName);
  await cache.addAll([...new Set(assets), '/manifest.webmanifest', '/chat-192.png', '/chat-512.png']);
  for (const style of assets.filter(url => url.endsWith('.css'))) {
    const css = await (await cache.match(style)).text();
    const fonts = [...css.matchAll(/url\(["']?(\.\/[^)"']+\.woff2)["']?\)/g)]
      .map(match => new URL(match[1], style).href);
    await cache.addAll([...new Set(fonts)]);
  }
  await cache.put('/', page);
  await self.skipWaiting();
})()));
self.addEventListener('activate', event => event.waitUntil((async () => {
  for (const key of await caches.keys()) if (key.startsWith('chat-shell-') && key !== cacheName) await caches.delete(key);
  await self.clients.claim();
})()));
self.addEventListener('fetch', event => {
  const request = event.request;
  const url = new URL(request.url);
  if (request.method !== 'GET' || url.origin !== self.location.origin || url.pathname.startsWith('/api/')) return;
  if (request.mode === 'navigate') event.respondWith(fetch(request).catch(() => caches.match('/')));
  else if (url.pathname.startsWith('/assets/') || url.pathname.startsWith('/chat-'))
    event.respondWith(caches.match(request).then(result => result || fetch(request)));
});
self.addEventListener('push', event=>{
  let data;
  try {data=event.data.json()} catch {return}
  if(!Number.isSafeInteger(data.chatId)||data.chatId<1)return;
  event.waitUntil(self.registration.showNotification('Чат',{body:'Новое сообщение',tag:'chat-'+data.chatId,data:{chatId:data.chatId}}));
});
self.addEventListener('notificationclick', event => {
  event.notification.close();
  const chatId = Number(event.notification.data?.chatId);
  if (!Number.isSafeInteger(chatId) || chatId < 1) return;
  event.waitUntil((async () => {
    const windows = await self.clients.matchAll({ type: 'window', includeUncontrolled:true });
    const window = windows.find(client => new URL(client.url).origin === self.location.origin);
    if (window) {
      await window.focus();
      window.postMessage({ type:'open-chat', chatId });
    } else await self.clients.openWindow('/#chat=' + chatId);
  })());
});
