import { Capacitor, registerPlugin } from '@capacitor/core';
import { App as AndroidApp } from '@capacitor/app';
import { Centrifuge } from 'centrifuge';

export type User = { id: number; login: string; name: string };
export type Member = User & { role: 'owner' | 'admin' | 'member' };
export type Chat = {
  id: number; title: string; kind: 'private' | 'group' | 'channel'; role: Member['role'];
  last_read_seq: number; peer_read_seq: number; unread: number;
  preview: string; latest_at: string | null; latest_seq: number;
  history_cleared_seq?: number;
  pinned: boolean; muted: boolean; folder_id: number | null; peer_id: number | null; description: string; public: boolean;
  avatar_id: number | null; discussion_id: number | null; disappearing_seconds: number; peer_delivered_seq: number;
};
export type Attachment = { id: number; name: string; size: number; mime: string };
export type Quote = { id: number; author: string; sender_id?:number; text: string; deleted: boolean; version: number };
export type Message = {
  id: number; chat_id: number; sender_id: number; author: string; seq: number;
  client_message_id: string; text: string; version: number; created_at: string;
  edited_at: string | null; deleted_at: string | null; reply: Quote | null; file: Attachment | null;
  files: Attachment[]; forwarded_author: string | null; expires_at: string | null; thread_id: number | null;
};
export type History = { items: Message[]; before_seq: number | null; after_seq: number | null; history_cleared_seq?: number };
export type ChatEvent = { id: string; type: string; chat_id: number; data?: {user_id?: number;sender_id?:number} };
type NativeBridge = {
  readToken(): Promise<{ token?: string }>;
  writeToken(value: { token: string }): Promise<void>;
  clearToken(): Promise<void>;
  copyInviteLink?(value: { link: string }): Promise<void>;
  notify?(value: {title:string; body:string; chatId:number}): Promise<void>;
  setUnread?(value: number): Promise<void>;
  onOpenChat?(callback: (id:number) => void): () => void;
  saveFile(value: { name: string; mime: string; data: string }): Promise<{ saved: boolean }>;
};
declare global { interface Window { chatDesktop?: NativeBridge } }

const android = Capacitor.getPlatform() === 'android';
const bridge = window.chatDesktop ?? (android ? registerPlugin<NativeBridge>('ChatDevice') : undefined);
export const native = !!bridge;
export const service = native ? String(import.meta.env.VITE_CHAT_SERVER ?? '') : location.origin;
const base = service + '/api/v1';
let token = '';

export class ApiError extends Error {
  constructor(public status: number, public code: string, message: string) { super(message); }
}
async function errorFor(response: Response) {
  const data = await response.json().catch(() => null);
  return new ApiError(response.status, data?.error?.code ?? '', data?.error?.message ?? 'Сервер вернул ошибку');
}
function authHeaders() { return token ? { Authorization: 'Bearer ' + token } : undefined; }

export async function api<T>(path: string, method = 'GET', body?: unknown): Promise<T> {
  const headers = new Headers(authHeaders());
  if (body !== undefined) headers.set('Content-Type', 'application/json');
  const response = await fetch(base + path, {
    method, headers, credentials: native ? 'omit' : 'same-origin',
    body: body === undefined ? undefined : JSON.stringify(body)
  });
  if (!response.ok) throw await errorFor(response);
  return response.status === 204 ? undefined as T : await response.json() as T;
}

export async function sessionStart(register: boolean, input: { login: string; password: string; name?: string }) {
  type Result = { user: User; token?: string };
  if (register) {
    const result = await api<Result>('/auth/register', 'POST', input);
    if (!native) return result.user;
  }
  const result = await api<Result>(native ? '/auth/device/login' : '/auth/login', 'POST',
    { login: input.login, password: input.password });
  if (bridge && result.token) {
    await bridge.writeToken({ token: result.token });
    token = result.token;
  }
  return result.user;
}

export async function restore() {
  if (bridge) token = (await bridge.readToken()).token ?? '';
  return api<User>('/users/me');
}
export async function clearSession() {
  token = '';
  await bridge?.clearToken();
}
export async function copyInviteLink(link: string): Promise<boolean> {
  if (bridge?.copyInviteLink) {
    try { await bridge.copyInviteLink({ link }); return true; }
    catch { /* Older native apps can fall back to the browser clipboard. */ }
  }
  if (!navigator.clipboard) return false;
  try { await navigator.clipboard.writeText(link); return true; }
  catch { return false; }
}

export function socket() {
  const url = new URL('/ws', service);
  url.protocol = url.protocol === 'https:' ? 'wss:' : 'ws:';
  return new Centrifuge(url.href, native ? {
    getData: async () => ({ ticket: (await api<{ticket: string}>('/auth/ws-ticket', 'POST')).ticket })
  } : {});
}

export function upload(file: File, progress: (fraction: number) => void): Promise<Attachment> {
  return new Promise((resolve, reject) => {
    const request = new XMLHttpRequest();
    request.open('POST', base + '/files');
    request.timeout = 90_000;
    request.responseType = 'json';
    if (token) request.setRequestHeader('Authorization', 'Bearer ' + token);
    request.upload.onprogress = event => {
      if (event.lengthComputable) progress(event.loaded / event.total);
    };
    request.onload = () => {
      if (request.status === 201) resolve(request.response);
      else {
        const error = request.response?.error;
        reject(new ApiError(request.status, error?.code ?? '', error?.message ?? 'Не удалось загрузить файл'));
      }
    };
    request.onerror = request.ontimeout = () => reject(new Error('Не удалось загрузить файл. Проверьте соединение.'));
    const form = new FormData();
    form.append('file', file, file.name);
    request.send(form);
  });
}
export const desktop = window.chatDesktop;

export type UploadState = {id:string; size:number; offset:number; file:Attachment | null};
export async function resumeUpload(file:File, previous: string | undefined, update:(state:UploadState)=>void) {
  let state=previous ? await api<UploadState>('/uploads/'+previous) : await api<UploadState>('/uploads','POST',{name:file.name,size:file.size});
  update(state);
  while (!state.file && state.offset<file.size) {
    const result=await fetch(base+'/uploads/'+state.id+'?offset='+state.offset,{
      method:'PUT', headers:authHeaders(), credentials:native?'omit':'same-origin', body:file.slice(state.offset,state.offset+2*1024*1024)
    });
    if (!result.ok) throw await errorFor(result);
    state=await result.json() as UploadState; update(state);
  }
  if (!state.file) throw new Error('Файл не сохранён');
  return state.file;
}
export function mediaURL(file: Attachment) { return native ? null : base+'/files/'+file.id; }
export async function fileBlob(file: Attachment, signal?: AbortSignal) {
  const result = await fetch(base + '/files/' + file.id, {
    credentials: native ? 'omit' : 'same-origin', headers: authHeaders(), signal
  });
  if (!result.ok) throw await errorFor(result);
  return result.blob();
}
export async function saveAttachment(file: Attachment) {
  const blob = await fileBlob(file);
  if (bridge) {
    const data = await new Promise<string>((resolve, reject) => {
      const reader = new FileReader();
      reader.onload = () => resolve(String(reader.result).split(',')[1] ?? '');
      reader.onerror = reject;
      reader.readAsDataURL(blob);
    });
    return (await bridge.saveFile({ name: file.name, mime: file.mime, data })).saved;
  }
  const href = URL.createObjectURL(blob);
  const a = document.createElement('a');
  a.href = href; a.download = file.name; a.click();
  setTimeout(() => URL.revokeObjectURL(href), 10_000);
  return true;
}
export async function androidEvents(back: () => void, foreground: (active: boolean) => void) {
  if (!android) return;
  await AndroidApp.toggleBackButtonHandler({ enabled: true });
  const a = await AndroidApp.addListener('backButton', back);
  const b = await AndroidApp.addListener('appStateChange', state => foreground(state.isActive));
  return () => { void a.remove(); void b.remove(); };
}
export function explain(error: unknown) {
  if (error instanceof ApiError) return error.message;
  if (error instanceof TypeError) return 'Нет связи с сервером. Проверьте подключение.';
  return error instanceof Error ? error.message : 'Что-то пошло не так. Попробуйте ещё раз.';
}
