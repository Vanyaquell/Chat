const { app, BrowserWindow, clipboard, dialog, ipcMain, net, protocol, safeStorage, Tray, Menu, Notification, nativeImage } = require('electron');
const { readFile, rename, rm, writeFile } = require('node:fs/promises');
const { join, resolve, sep } = require('node:path');
const { pathToFileURL } = require('node:url');
const { serviceOrigin } = require('./package.json');

protocol.registerSchemesAsPrivileged([{
  scheme: 'chat', privileges: { standard: true, secure: true, supportFetchAPI: true, corsEnabled: true }
}]);

const origin = 'chat://app';
const storage = () => join(app.getPath('userData'), 'session.enc');
let window, tray, quitting=false;
const notifications=new Set();
function reveal(chatId) {
  if (!window || window.isDestroyed()) return;
  if (window.isMinimized()) window.restore();
  window.show(); window.focus();
  if (Number.isSafeInteger(chatId) && chatId>0) window.webContents.send('chat:open',chatId);
}
function updateTray(unread) {
  const caption='Чат · '+unread+' непрочитанных';
  tray?.setToolTip(caption);
  tray?.setContextMenu(Menu.buildFromTemplate([{label:caption,enabled:false},{label:'Открыть чат',click:()=>reveal()},{label:'Выход',click:()=>app.quit()}]));
}
function authorized(event) {
  const frame = event.senderFrame;
  if (!frame || frame.parent || event.sender !== window?.webContents || !frame.url.startsWith(origin + '/')) {
    throw new Error('Недопустимый источник запроса');
  }
}
function createWindow() {
  window = new BrowserWindow({
    width: 1160, height: 760, minWidth: 360, minHeight: 510, backgroundColor: '#f0eff2',
    autoHideMenuBar: true,
    webPreferences: {
      preload: join(__dirname, 'preload.cjs'), contextIsolation: true, sandbox: true,
      nodeIntegration: false, webSecurity: true
    }
  });
  const session = window.webContents.session;
  session.setPermissionCheckHandler(() => false);
  session.setPermissionRequestHandler((_contents, _permission, done) => done(false));
  window.webContents.setWindowOpenHandler(() => ({ action: 'deny' }));
  window.webContents.on('will-navigate', event => event.preventDefault());
  window.on('close', event=>{if(!quitting && tray){event.preventDefault();window.hide()}});
  void window.loadURL(origin + '/');
}
app.whenReady().then(() => {
  const web = resolve(__dirname, 'web');
  protocol.handle('chat', async request => {
    const url = new URL(request.url);
    if (url.hostname !== 'app' || request.method !== 'GET') return new Response(null, { status: 404 });
    let filename;
    try { filename = resolve(web, '.' + decodeURIComponent(url.pathname === '/' ? '/index.html' : url.pathname)); }
    catch { return new Response(null, { status: 404 }); }
    if (!filename.startsWith(web + sep)) return new Response(null, { status: 404 });
    const asset = await net.fetch(pathToFileURL(filename).href).catch(() => null);
    if (!asset?.ok) return new Response(null, { status: 404 });
    const headers = new Headers(asset.headers);
    const ws = serviceOrigin.replace(/^https:/, 'wss:');
    headers.set('Content-Security-Policy', "default-src 'self'; style-src 'self' 'unsafe-inline'; img-src 'self' blob: data:; media-src 'self' blob:; connect-src " + serviceOrigin + ' ' + ws + "; object-src 'none'; base-uri 'none'; frame-src 'none'");
    return new Response(asset.body, { headers });
  });

  ipcMain.handle('chat:token:get', async event => {
    authorized(event);
    try { return { token: safeStorage.decryptString(await readFile(storage())) }; }
    catch (error) { if (error.code === 'ENOENT') return {}; throw error; }
  });
  ipcMain.handle('chat:token:set', async (event, { token }) => {
    authorized(event);
    if (!/^[\w-]{43}$/.test(token) || !safeStorage.isEncryptionAvailable()) throw new Error('Не удалось сохранить сессию');
    const temporary = storage() + '.tmp';
    await writeFile(temporary, safeStorage.encryptString(token));
    await rename(temporary, storage());
  });
  ipcMain.handle('chat:token:clear', async event => {
    authorized(event); await rm(storage(), { force: true });
  });
  ipcMain.handle('chat:invite:copy', (event, { link }) => {
    authorized(event);
    if (typeof link !== 'string' || !link.startsWith(serviceOrigin + '/#invite=') ||
        !/^[\w-]{43}$/.test(link.slice((serviceOrigin + '/#invite=').length))) {
      throw new Error('Недопустимая ссылка приглашения');
    }
    clipboard.writeText(link);
  });
  ipcMain.handle('chat:file:save', async (event, { name, data }) => {
    authorized(event);
    if (typeof name !== 'string' || typeof data !== 'string' || data.length > 69905068) throw new Error('Недопустимое вложение');
    const normalized = name.replace(/[<>:"/\\|?*\p{Cc}]/gu, '_').slice(0, 180);
    const content = Buffer.from(data, 'base64');
    if (!content.length || content.length > 50 * 1024 * 1024) throw new Error('Недопустимый размер файла');
    const result = await dialog.showSaveDialog(window, { defaultPath: join(app.getPath('downloads'), normalized || 'attachment') });
    if (result.canceled || !result.filePath) return { saved: false };
    await writeFile(result.filePath, content);
    return { saved: true };
  });
  ipcMain.handle('chat:unread', (event, unread)=>{
    authorized(event);
    if (Number.isSafeInteger(unread) && unread>=0) updateTray(unread);
  });
  ipcMain.handle('chat:notify',(event,item)=>{
    authorized(event);
    if(!item || typeof item.title!=='string' || typeof item.body!=='string' || !Number.isSafeInteger(item.chatId) || !Notification.isSupported())return;
    const notification=new Notification({title:item.title.slice(0,100),body:item.body.slice(0,200)});
    notification.on('click',()=>reveal(item.chatId));
    notification.on('close',()=>notifications.delete(notification));
    notification.on('failed',()=>notifications.delete(notification));
    notifications.add(notification); notification.show();
  });
  app.setAppUserModelId('local.chat.messenger');
  const icon=nativeImage.createFromPath(join(web,'chat-192.png'));
  if(!icon.isEmpty()) { tray=new Tray(icon.resize({width:24,height:24}));tray.on('click',()=>reveal());updateTray(0); }
  createWindow();
});
app.on('before-quit',()=>{quitting=true;tray?.destroy()});
app.on('window-all-closed', () => app.quit());
