<script lang="ts">
  import { onMount, tick } from 'svelte';
  import { ArrowDown, ArrowLeft, ArrowRight, Bell, BellOff, Check, ChevronDown, LogOut, MessageCircle, Moon, MoreHorizontal, PanelRight, Paperclip, Pin, Plus, Search, Send, Settings2, Sun, Users, X } from 'lucide-svelte';
  import { androidEvents, api, ApiError, clearSession, explain, restore, saveAttachment, sessionStart, socket, resumeUpload, desktop, native, type Attachment, type Chat, type ChatEvent, type History, type Member, type Message, type User } from './api';
  import MessageItem, {type Reaction} from './MessageItem.svelte';
  import ChatTools, {type Folder, type Hit, type Tool} from './ChatTools.svelte';
  import Avatar from './Avatar.svelte';
  import {cacheAccount,cacheHistory,clearOffline,offlineCache} from './offline';
  import {connectPush} from './push';
  import { color, day, initials, inviteToken, shortDate, size } from './ui';

  type Draft = { text: string; files?: {source:File; id?:string; uploaded?:Attachment}[]; reply?: Message; edit?: Message; key?: string; busy: boolean; progress: number; err: string };
  type Panel = 'profile' | 'create' | 'members' | 'confirm' | 'image';
  const blank = (): Draft => ({ text: '', busy: false, progress: -1, err: '' });
  let user = $state<User | null>(null), starting = $state(true), registering = $state(false);
  let login = $state(''), password = $state(''), name = $state(''), authError = $state(''), authBusy = $state(false);
  let chats = $state<Chat[]>([]), activeId = $state<number | null>(null);
  let discussion=$state<Chat>(), threadId=$state<number>(), channelBack=$state<Chat>();
  const active = $derived(chats.find(chat => chat.id === activeId) ?? (discussion?.id===activeId?discussion:undefined));
  let tool=$state<Tool>(), toolTarget=$state<number>(), toolMessage=$state<Message>(), toolScope=$state('');
  let folders=$state<Folder[]>([]), selectedFolder=$state(0), myContacts=$state<(User & {alias:string;saved:boolean})[]>([]), myAvatar=$state<number>();
  let chatFilter=$state<'all'|'private'|'channel'>('all'), detailsOpen=$state(false);
  let detailsToggle=$state<HTMLButtonElement>(), detailsClose=$state<HTMLButtonElement>();
  const chatKinds=[{id:'all',label:'Все'},{id:'private',label:'Личные'},{id:'channel',label:'Каналы'}] as const;
  const visibleChats=$derived(chats.filter(chat=>(!selectedFolder || chat.folder_id===selectedFolder) && (chatFilter==='all' || chat.kind===chatFilter)));
  let reactions=$state<Reaction[]>([]), pins=$state<Hit[]>([]), pinIndex=$state(0), displayPin=$derived(pins[pinIndex]);
  let typingUser=$state(0), typingTimer:ReturnType<typeof setTimeout>, typingSent=0;
  let theme=$state(localStorage.getItem('chat-theme')??'light'), notice=$state<{id:number;title:string}>();
  let roomKind=$state<'group'|'channel'>('group'), roomDescription=$state(''), roomPublic=$state(false);
  const delivered=new Map<number,number>();
  $effect(()=>{
    document.documentElement.dataset.theme=theme;
    document.querySelector('meta[name="theme-color"]')?.setAttribute('content',theme==='dark'?'#141416':'#f0eff2');
    localStorage.setItem('chat-theme',theme);
  });
  function toggleTheme(){theme=theme==='light'?'dark':'light'}
  async function toggleDetails(open:boolean){
    detailsOpen=open;
    await tick();
    (open?detailsClose:detailsToggle)?.focus();
  }
  function openTool(next:Tool,target?:number,message?:Message,scope=''){
    closePanel(); tool=next; toolTarget=target;toolMessage=message;toolScope=scope;
  }
  function openInvitation(token:string){openTool('invite',undefined,undefined,token)}
  function openLocationInvitation(){
    const token=inviteToken(new URLSearchParams(location.hash.slice(1)).get('invite')??'');
    if(user && token)openInvitation(token);
  }
  async function refreshPersonal(){
    const who=user?.id; if(!who)return;
    try{
      const [list,contacts,profile]=await Promise.all([api<Folder[]>('/folders'),api<typeof myContacts>('/contacts'),api<{avatar_id?:number}>('/users/'+who+'/profile')]);
      if(user?.id===who){folders=list;myContacts=contacts;myAvatar=profile.avatar_id}
    }catch(error){if(navigator.onLine)report(error)}
  }
  async function refreshMessageTools(id:number,version:number){
    if(!current(id,version))return;
    const from=messages[0]?.seq??0,to=messages.at(-1)?.seq??0;
    const [notes,votes]=await Promise.all([api<Hit[]>('/chats/'+id+'/pins'),api<Reaction[]>('/chats/'+id+'/reactions?from='+from+'&to='+to)]);
    if(current(id,version)){pins=notes.filter(note=>(note.thread_id??undefined)===threadId);pinIndex=Math.min(pinIndex,Math.max(0,pins.length-1));reactions=votes}
  }
  function acknowledge(chat:Chat){
    if(!chat.latest_seq||chat.latest_seq<=(delivered.get(chat.id)??0))return;
    delivered.set(chat.id,chat.latest_seq);
    void api('/chats/'+chat.id+'/delivered','POST',{seq:chat.latest_seq}).catch(()=>{if(delivered.get(chat.id)===chat.latest_seq)delivered.delete(chat.id)});
  }
  async function openChat(id:number,jump?:number){
    try{choose(chats.find(c=>c.id===id)??await api<Chat>('/chats/'+id),undefined,undefined,jump);notice=undefined}catch(error){report(error)}
  }
  async function jumpHit(hit:Hit){
    try{
      if(hit.thread_id){
        const parent=chats.find(c=>c.discussion_id===hit.chat_id);
        if(parent){await openComments(parent,hit.thread_id,hit.id);return}
      }else if(activeId!==hit.chat_id){await openChat(hit.chat_id,hit.id);return}
      if(activeId===hit.chat_id)await jumpTo(hit.id);
    }catch(error){report(error)}
  }
  async function openComments(chat:Chat,id:number,jump?:number){
    if(!chat.discussion_id){notify('Комментарии доступны у постов канала');return}
    const child=await api<Chat>('/chats/'+chat.discussion_id);
    choose(child,id,chat,jump);
  }
  function messageAction(message:Message,action:string,emoji?:string,mine?:boolean){
    if(action==='toggleReaction'){
      void api('/messages/'+message.id+'/reactions',mine?'DELETE':'PUT',{emoji}).then(()=>queueSync()).catch(report);
    }else if(action==='comments'&&active){void openComments(active,message.id).catch(report)}
    else openTool(action as Tool,undefined,message);
  }
  function typing(){
    if(!activeId || Date.now()-typingSent<2300)return;
    typingSent=Date.now();void api('/chats/'+activeId+'/typing','POST').catch(()=>{});
  }
  let messages = $state<Message[]>([]), older = $state<number | null>(null), loading = $state(false), paging = $state(false), pinned = $state(true), threadError = $state('');
  let viewport = $state<HTMLDivElement>(), feedContent = $state<HTMLDivElement>(), input = $state<HTMLTextAreaElement>(), picker = $state<HTMLInputElement>();
  let lastScrollTop = 0;
  $effect(() => {
    if (!viewport || !feedContent) return;
    const resize = new ResizeObserver(() => { if (pinned) goBottom(); });
    resize.observe(viewport);
    resize.observe(feedContent);
    return () => resize.disconnect();
  });
  let generation = 0, accountGeneration = 0, through = 0, clearedThrough = 0, foreground = true;
  let offline=$state(false), removePush: (()=>void)|undefined;
  let connection = $state(false), transport: ReturnType<typeof socket> | undefined;
  let query = $state(''), people = $state<User[]>([]), searching = $state(false), searchError = $state('');
  let groupQuery = $state(''), groupPeople = $state<User[]>([]), members = $state<Member[]>([]);
  let memberActions = $state<number | null>(null);
  const memberRoles = { owner: 'Владелец', admin: 'Администратор', member: 'Участник' };
  let panel = $state<Panel | null>(null), value = $state(''), panelError = $state(''), panelBusy = $state(false), image = $state('');
  let confirmTitle = $state(''), confirmText = $state(''), confirmAction: () => Promise<void>;
  let toast = $state(''), toastTimer: ReturnType<typeof setTimeout>, readTimer: ReturnType<typeof setTimeout>;
  const readPending = new Set<number>();
  let drafts = $state<Record<number, Draft>>({});
  const draft = $derived(activeId === null ? undefined : drafts[activeId]);

  function notify(message: string) {
    toast = message;
    clearTimeout(toastTimer);
    toastTimer = setTimeout(() => toast = '', 3500);
  }
  async function expire() {
    transport?.disconnect();removePush?.();removePush=undefined;
    if(!native)clearOffline();offline=false;
    accountGeneration++; generation++; full = false; events.length = 0;
    void desktop?.setUnread?.(0);
    user = null; registering = false; activeId = null; chats = []; messages = []; drafts = {}; query = '';
    myContacts=[];folders=[];selectedFolder=0;chatFilter='all';detailsOpen=false;pins=[];reactions=[];notice=undefined;delivered.clear();tool=undefined;
    closePanel();
    await clearSession().catch(() => {});
  }
  function report(error: unknown) {
    if (error instanceof ApiError && error.status === 401) {
      void expire(); authError = error.message;
    } else notify(explain(error));
  }
  async function authenticate(event: SubmitEvent) {
    event.preventDefault();
    authBusy = true; authError = '';
    try {
      const account = await sessionStart(registering, { login, password, name });
      password = ''; enter(account);
    } catch (error) { authError = explain(error); }
    finally { authBusy = false; }
  }
  function enter(account: User) {
    accountGeneration++; user = account; offline=false;transport?.disconnect(); connection = false;
    void refreshPersonal();
    removePush?.();
    const initialAccount=accountGeneration;
    void connectPush(id=>{if(accountGeneration===initialAccount)void openChat(id)}).then(dispose=>{
      if(accountGeneration===initialAccount)removePush=dispose;else dispose?.();
    }).catch(()=>{});
    const params=new URLSearchParams(location.hash.slice(1));
    openLocationInvitation();
    const chat=Number(params.get('chat'));if(chat>0)void openChat(chat);
    try {
      const client = socket();
      transport = client;
      client.on('connecting', () => { if (client === transport) connection = false; });
      client.on('disconnected', ({ code }) => {
        if (client !== transport || !user) return;
        connection = false;
        if (code >= 3500) void api<User>('/users/me').catch(report);
      });
      client.on('connected', () => { if (client === transport) { connection = true; queueSync(true); } });
      client.on('publication', context => {
        if (client !== transport || !user) return;
        const event = context.data as ChatEvent;
        if(event.type==='typing'){
          if(event.chat_id===activeId && event.data?.user_id!==user.id){typingUser=event.data?.user_id??0;clearTimeout(typingTimer);typingTimer=setTimeout(()=>typingUser=0,4200)}
          return;
        }
        if(event.type==='account.updated'||event.type==='settings.updated')void refreshPersonal();
        if(event.type==='message.created' && event.data?.sender_id!==user.id){
          const chat=chats.find(item=>item.id===event.chat_id);
          if(chat && !chat.muted && activeId!==chat.id){
            notice={id:chat.id,title:chat.title};
            if(document.hidden){
              if(desktop)void desktop.notify?.({chatId:chat.id,title:chat.title,body:'Новое сообщение'});
              else if('Notification' in window && Notification.permission==='granted' && 'serviceWorker' in navigator)
                void navigator.serviceWorker.getRegistration().then(async registration=>{
                  if(registration && !await registration.pushManager.getSubscription())await registration.showNotification(chat.title,{body:'Новое сообщение',data:{chatId:chat.id},tag:'chat-'+chat.id});
                }).catch(()=>{});
            }
          }
        }
        if (event.type === 'chat.removed' && activeId === event.chat_id) {
          closeThread(); notify('Доступ к чату закрыт');
        }
        events.push(event); queueSync();
      });
      client.connect();
    } catch (error) { report(error); }
    queueSync(true);
  }
  function wake() {
    if(!foreground)return;
    if(offline && navigator.onLine){void restore().then(enter).catch(report);return}
    if (!user) return;
    if (transport?.state === 'disconnected') transport.connect();
    queueSync(true); scheduleRead();
  }
  onMount(() => {
    let dispose: (() => void) | undefined, mounted = true;
    const removeDesktop=desktop?.onOpenChat?.(id=>void openChat(id));
    const onNotice=(event:MessageEvent)=>{if(event.data?.type==='open-chat' && Number.isSafeInteger(event.data.chatId))void openChat(event.data.chatId)};
    if('serviceWorker' in navigator)navigator.serviceWorker.addEventListener('message',onNotice);
    restore().then(account => { if (mounted) enter(account); }).catch(error => {
      if(error instanceof ApiError && error.status===401){if(!native)clearOffline();return}
      const cache=!native && offlineCache();
      if(error instanceof TypeError && cache){user=cache.user;chats=cache.chats;offline=true}
      else authError=explain(error);
    }).finally(() => { starting = false; });
    window.addEventListener('focus', wake);
    window.addEventListener('online', wake);
    window.addEventListener('hashchange', openLocationInvitation);
    document.addEventListener('visibilitychange', wake);
    void androidEvents(back, active => { foreground = active; if (active) wake(); }).then(cleanup => {
      if (mounted) dispose = cleanup;
      else cleanup?.();
    }).catch(report);
    return () => {
      mounted = false; dispose?.(); transport?.disconnect();
      window.removeEventListener('focus', wake);
      window.removeEventListener('online', wake);
      window.removeEventListener('hashchange', openLocationInvitation);
      document.removeEventListener('visibilitychange', wake);
      clearTimeout(toastTimer); clearTimeout(readTimer);clearTimeout(typingTimer);removeDesktop?.();
      if('serviceWorker' in navigator)navigator.serviceWorker.removeEventListener('message',onNotice);
    };
  });
  async function logout() {
    await panelAction(async () => {
      try { await api('/auth/logout', 'POST'); }
      catch (error) { if (!(error instanceof ApiError && error.status === 401)) throw error; }
      await expire();
    });
  }
  function searchUsers(value: string, commit: (list: User[]) => void, fail: (message: string) => void, done: () => void = () => {}) {
    let current = true;
    const task = setTimeout(async () => {
      try {
        const results = await api<User[]>('/users/search?q=' + encodeURIComponent(value));
        if (current) commit(results);
      } catch (error) { if (current) fail(explain(error)); }
      finally { if (current) done(); }
    }, 180);
    return () => { current = false; clearTimeout(task); };
  }
  $effect(() => {
    const term = query.trim();
    people = []; searchError = ''; searching = !!term;
    if (term) return searchUsers(term, result => people = result, error => searchError = error, () => searching = false);
  });
  $effect(() => {
    const term = groupQuery.trim();
    groupPeople = [];
    if (term && panel === 'members') return searchUsers(term, result => groupPeople = result, error => panelError = error);
  });
  async function startPrivate(person: User) {
    try {
      const chat = await api<Chat>('/chats', 'POST', { kind: 'private', user_id: person.id });
      query = ''; choose(chat); queueSync();
    } catch (error) { report(error); }
  }
  function choose(chat: Chat, thread?:number, parent?:Chat,jump?:number) {
    if (!thread && !chats.some(c => c.id === chat.id)) chats = [chat, ...chats];
    if (activeId === chat.id && threadId===thread){if(jump)void jumpTo(jump);return}
    discussion=thread?chat:undefined;threadId=thread;channelBack=parent;detailsOpen=false;
    pins=[];reactions=[];typingUser=0;
    generation++; activeId = chat.id; drafts[chat.id] ??= blank();
    clearedThrough = chat.history_cleared_seq??0;
    messages = []; through = clearedThrough; older = null; loading = true; paging = false; threadError = ''; pinned = true;
    if(offline){messages=(offlineCache()?.history[chat.id]??[]).filter(item=>item.seq>clearedThrough&&(!item.expires_at||Date.parse(item.expires_at)>Date.now()));loading=false}
    else void initialHistory(chat.id, generation,jump);
  }
  function closeThread() {
    closePanel(); tool=undefined; generation++; activeId = null;threadId=undefined;discussion=undefined;channelBack=undefined;detailsOpen=false; messages = []; loading = false; paging = false;
  }
  function back() {
    if (tool) tool=undefined;
    else if (panel) closePanel();
    else if (detailsOpen) void toggleDetails(false);
    else if (channelBack) choose(channelBack);
    else if (activeId !== null) closeThread();
    else if (query) query = '';
  }
  function current(id: number, version: number) { return activeId === id && generation === version; }
  function handleThreadError(error: unknown, id: number, version: number) {
    if (!current(id, version)) return;
    if (error instanceof ApiError && [403, 404].includes(error.status)) {
      closeThread(); queueSync(); notify('Доступ к чату закрыт');
    } else if (error instanceof ApiError && error.status === 401) report(error);
    else threadError = explain(error);
  }
  function applyHistoryClear(value?: number) {
    if (value===undefined || value<=clearedThrough) return;
    clearedThrough=value;
    through=Math.max(through,value);
    if (older!==null && older<=value+1) older=null;
    pins=pins.filter(pin=>pin.seq>value);
    if(draft?.edit && draft.edit.seq<=value && activeId!==null) drafts[activeId]=blank();
    else if(draft?.reply && draft.reply.seq<=value) draft.reply=undefined;
    if(tool==='gallery' || (toolMessage && toolMessage.seq<=value)) tool=undefined;
    if(panel==='image')closePanel();
    merge([]);
  }
  function beforeCursor(seq:number|null) {
    return seq!==null && seq>clearedThrough+1 ? seq : null;
  }
  function merge(incoming: Message[], authoritative = false) {
    const map = new Map(messages.map(message => [message.id, message]));
    for (const message of incoming) {
      const previous = map.get(message.id);
      if (previous && (previous.version > message.version || (!authoritative && previous.version === message.version))) continue;
      if (previous?.reply && message.reply && previous.reply.version > message.reply.version)
        map.set(message.id, { ...message, reply: previous.reply });
      else map.set(message.id, message);
    }
    messages = [...map.values()].filter(item=>item.seq>clearedThrough&&(!item.expires_at || Date.parse(item.expires_at)>Date.now())).sort((a,b) => a.seq - b.seq);
    if(!native&&!offline&&!threadId&&activeId!==null)cacheHistory(activeId,messages);
  }
  const getHistory = (id: number, query = '') => api<History>('/chats/' + id + '/messages' + query + (threadId?(query?'&':'?')+'thread_id='+threadId:''));
  async function initialHistory(id: number, version: number,jump?:number) {
    try {
      const page = await getHistory(id);
      if (!current(id, version)) return;
      applyHistoryClear(page.history_cleared_seq);
      merge(page.items, true); older = beforeCursor(page.before_seq); through = Math.max(clearedThrough,page.items.at(-1)?.seq??0);
      loading = false; threadError = '';
      await tick();
      if (current(id, version)) {
        if(jump){pinned=false;await jumpTo(jump)}else goBottom();
      }
      queueSync();
    } catch (error) {
      if (current(id, version)) loading = false;
      handleThreadError(error, id, version);
    }
  }

  let syncing = false, dirty = false, full = false;
  const events: ChatEvent[] = [];
  function queueSync(all = false) {
    dirty = true; full ||= all;
    if (!syncing && user && !offline) void synchronize();
  }
  async function synchronize() {
    syncing = true;
    try {
      while (dirty && user) {
        dirty = false;
        const account = accountGeneration, version = generation, id = activeId;
        const refresh = full; full = false;
        const batch = events.splice(0);
        const snapshot = await api<Chat[]>('/chats');
        if (account !== accountGeneration) continue;
        if (version !== generation) { full ||= refresh; dirty = true; continue; }
        chats = snapshot;
        if(!native&&user)cacheAccount(user,snapshot);
        for(const item of snapshot)if(item.unread)acknowledge(item);
        void desktop?.setUnread?.(snapshot.filter(item=>!item.muted).reduce((sum,item)=>sum+item.unread,0));
        if (id === null || !current(id, version)) continue;
        const chat = snapshot.find(c => c.id === id) ?? (threadId ? await api<Chat>('/chats/'+id).catch(()=>undefined) : undefined);
        if (!current(id, version)) continue;
        if (!chat) { closeThread(); continue; }
        if(threadId && channelBack){
          const parent=snapshot.find(c=>c.id===channelBack?.id);
          if(parent && (parent.history_cleared_seq??0)>(channelBack.history_cleared_seq??0)){
            choose(parent);
            continue;
          }
          if(parent)channelBack=parent;
          discussion=chat;
        }
        applyHistoryClear(chat.history_cleared_seq);
        if (panel === 'members' && (refresh || batch.some(event => event.chat_id === id && event.type === 'chat.updated')))
          void refreshMembers(id);
        if (loading) { full ||= refresh || batch.some(event => event.chat_id === id); continue; }
        if (!messages.length && threadError && refresh) { loading = true; await initialHistory(id, version); continue; }
        const updateRange = refresh || batch.some(event => event.chat_id === id && ['chat.updated', 'message.updated', 'message.deleted','history.cleared','history.expired'].includes(event.type));
        if (updateRange || chat.latest_seq > through) await reconcile(chat, version, updateRange);
        if(current(id,version))await refreshMessageTools(id,version);
        scheduleRead();
      }
    } catch (error) {
      full = true;
      if (user && (error instanceof ApiError || (connection && navigator.onLine))) report(error);
    } finally {
      syncing = false;
      if (dirty && user) queueMicrotask(() => { if (!syncing) void synchronize(); });
    }
  }
  async function reconcile(chat: Chat, version: number, refresh: boolean) {
    const id = chat.id;
    let cursor = refresh ? Math.max(clearedThrough,(messages[0]?.seq ?? 1) - 1) : through;
    const follow = pinned;
    try {
      do {
        const page = await getHistory(id, '?after_seq=' + cursor);
        if (!current(id, version)) return;
        applyHistoryClear(page.history_cleared_seq);
        merge(page.items, true);
        through = Math.max(through, page.items.at(-1)?.seq ?? 0);
        if (!page.after_seq || page.after_seq >= chat.latest_seq) break;
        cursor = page.after_seq;
      } while (true);
      threadError = '';
      await tick();
      if (follow && pinned && current(id, version)) goBottom();
    } catch (error) { handleThreadError(error, id, version); }
  }
  async function previousPage() {
    if (paging || !older || activeId === null) return;
    const id = activeId, version = generation, cursor = older;
    paging = true;
    try {
      const page = await getHistory(id, '?before_seq=' + cursor);
      if (!current(id, version)) return;
      const position = viewport?.scrollTop ?? 0, height = viewport?.scrollHeight ?? 0;
      applyHistoryClear(page.history_cleared_seq);
      merge(page.items, true); older = beforeCursor(page.before_seq);
      void refreshMessageTools(id,version).catch(report);
      await tick();
      if (viewport && current(id, version)) viewport.scrollTop = position + viewport.scrollHeight - height;
    } catch (error) { handleThreadError(error, id, version); }
    finally { if (current(id, version)) paging = false; }
  }
  function threadScroll() {
    if (!viewport) return;
    const position = viewport.scrollTop;
    // A scroll event queued by goBottom can arrive after an attachment increases the content height.
    if (!pinned || position !== lastScrollTop) {
      pinned = viewport.scrollHeight - position - viewport.clientHeight < 85;
    }
    lastScrollTop = position;
    if (viewport.scrollTop < 85 && !pinned) void previousPage();
    const top=viewport.getBoundingClientRect().top;
    const first=[...viewport.querySelectorAll<HTMLElement>('[data-seq]')].find(row=>row.getBoundingClientRect().bottom>=top);
    if(first && pins.length){const seq=Number(first.dataset.seq);pinIndex=pins.reduce((best,note,index)=>Math.abs(note.seq-seq)<Math.abs(pins[best].seq-seq)?index:best,0)}
    scheduleRead();
  }
  function goBottom() {
    if (viewport) {
      viewport.scrollTop = viewport.scrollHeight;
      lastScrollTop = viewport.scrollTop;
    }
    pinned = true; scheduleRead();
  }
  function scheduleRead() {
    clearTimeout(readTimer);
    readTimer = setTimeout(() => void markRead(), 100);
  }
  async function markRead() {
    if (offline || !foreground || document.hidden || !document.hasFocus() || !active || !viewport || loading) return;
    const id = active.id;
    if (readPending.has(id) || active.unread === 0) return;
    const area = viewport.getBoundingClientRect();
    let seq = active.last_read_seq;
    if (area.height < 1) return;
    for (const row of viewport.querySelectorAll<HTMLElement>('[data-seq]')) {
      const box = row.getBoundingClientRect();
      if (box.top < area.bottom && box.bottom > area.top) seq = Math.max(seq, Number(row.dataset.seq));
    }
    if (seq <= active.last_read_seq) return;
    readPending.add(id);
    try { await api('/chats/' + id + '/read', 'POST', { seq }); queueSync(); }
    catch (error) { if (navigator.onLine && !(error instanceof TypeError)) report(error); }
    finally { readPending.delete(id); }
  }
  async function jumpTo(id: number) {
    const version = generation, chat=activeId;
    if(chat && !messages.some(message=>message.id===id)){
      try{
        const window=await api<{items:Message[]}>('/chats/'+chat+'/around/'+id);
        if(!current(chat,version))return;
        // Replace the range when jumping so pagination can fill the earlier history without gaps.
        messages=[];merge(window.items,true);
        older=(messages[0]?.seq??0)>1 ? messages[0].seq:null;
        through=messages.at(-1)?.seq??0;
        pinned=false;await tick();queueSync();
      }catch(error){report(error);return}
    }
    if (version === generation) document.getElementById('message-' + id)?.scrollIntoView({ block: 'center', behavior: 'smooth' });
  }

  function setFile(event: Event) {
    const target = event.currentTarget as HTMLInputElement;
    const files=Array.from(target.files??[]); target.value='';
    if(!files.length || !draft)return;
    if(files.some(file=>file.size>50*1024*1024)){draft.err='Файл превышает 50 МиБ';return}
    if((draft.files?.length??0)+files.length>10){draft.err='До 10 вложений';return}
    draft.files=[...(draft.files??[]),...files.map(source=>({source}))]; draft.key=undefined;draft.err='';
  }
  function setReply(message: Message) {
    if (!draft || draft.busy || draft.edit) return;
    draft.reply = message; draft.key = undefined; input?.focus();
  }
  function editDraft(message: Message) {
    if (activeId === null || draft?.busy) return;
    const edit = () => {
      if (activeId === null) return;
      drafts[activeId] = { ...blank(), edit: message, text: message.text };
      void tick().then(() => input?.focus());
    };
    if (draft && (draft.text || draft.files?.length || draft.reply))
      confirm('Редактировать сообщение?', 'Текущий черновик будет очищен.', async () => edit());
    else edit();
  }
  async function send(event?: SubmitEvent) {
    event?.preventDefault();
    const id = activeId, d = draft;
    if (!id || !d || d.busy || (!d.text.trim() && !d.files?.length && !d.edit?.files?.length && !d.edit?.file)) return;
    if ([...d.text.trim()].length > 4000) { d.err = 'В сообщении может быть до 4000 символов'; return; }
    d.busy = true; d.err = '';
    try {
      let result: Message;
      if (d.edit) result = await api<Message>('/messages/' + d.edit.id, 'PATCH', { text: d.text });
      else {
        d.key ??= crypto.randomUUID();
        for(const [index,entry] of (d.files??[]).entries()){
          if(entry.uploaded)continue;
          d.progress=0;
          entry.uploaded=await resumeUpload(entry.source,entry.id,state=>{entry.id=state.id;d.progress=(index+state.offset/state.size)/(d.files?.length??1)});
        }
        result = await api<Message>('/chats/' + id + '/messages', 'POST', {
          client_message_id: d.key, text: d.text, reply_id: d.reply?.id, file_ids: d.files?.map(entry=>entry.uploaded!.id), thread_id: threadId
        });
      }
      drafts[id] = blank();
      if (id === activeId) {
        merge([result]);
        if (!d.edit) { await tick(); goBottom(); }
      }
      notify(d.edit ? 'Сообщение изменено' : 'Сообщение отправлено'); queueSync(!!d.edit);
    } catch (error) {
      if (error instanceof ApiError && ['attachment_unavailable','not_found'].includes(error.code)) for(const entry of d.files??[]){entry.uploaded=undefined;entry.id=undefined}
      d.err = explain(error);
      if (error instanceof ApiError && error.status === 401) report(error);
    } finally { d.busy = false; d.progress = -1; }
  }
  function composerKey(event: KeyboardEvent) {
    if (event.key === 'Enter' && !event.shiftKey && !event.isComposing && window.matchMedia('(min-width: 768px)').matches) {
      event.preventDefault(); void send();
    }
  }

  function openPanel(kind: Panel, initial = '') {
    value = initial; panelError = ''; panelBusy = false; memberActions = null; panel = kind;
  }
  function closePanel() { panel = null; panelError = ''; groupQuery = ''; image = ''; }
  function modal(node: HTMLDialogElement) { node.showModal(); }
  function confirm(title: string, text: string, action: () => Promise<void>) {
    confirmTitle = title; confirmText = text; confirmAction = action; openPanel('confirm');
  }
  async function panelAction(action: () => Promise<void>, close = true) {
    if (panelBusy) return;
    panelBusy = true; panelError = '';
    try { await action(); if (close) closePanel(); }
    catch (error) { panelError = explain(error); }
    finally { panelBusy = false; }
  }
  async function createGroup() {
    const chat = await api<Chat>('/chats', 'POST', { kind: roomKind, title: value, description: roomDescription, public: roomPublic });
    query = ''; choose(chat); queueSync();
  }
  async function refreshMembers(id: number) {
    try {
      const list = await api<Member[]>('/chats/' + id + '/members');
      if (id === activeId && panel === 'members') members = list;
    } catch (error) { if (id === activeId && panel === 'members') panelError = explain(error); }
  }
  function showMembers() {
    if (!activeId) return;
    members = []; openPanel('members'); void refreshMembers(activeId);
  }
  async function manageMember(person: User, remove: boolean) {
    const id = activeId;
    if (!id) return;
    await panelAction(async () => {
      if (remove) await api('/chats/' + id + '/members/' + person.id, 'DELETE');
      else await api('/chats/' + id + '/members', 'POST', { user_id: person.id });
      groupQuery = ''; await refreshMembers(id); queueSync();
    }, false);
  }
  function removeGroup(chat: Chat) {
    const owner = chat.role === 'owner';
    confirm(owner ? 'Удалить группу?' : 'Покинуть группу?',
      owner ? 'Группа и переписка исчезнут у всех участников.' : 'Чтобы вернуться, попросите владельца добавить вас снова.',
      async () => {
        if (owner) await api('/chats/' + chat.id, 'DELETE');
        else await api('/chats/' + chat.id + '/leave', 'POST');
        if (activeId === chat.id) closeThread();
        queueSync();
      });
  }
  function deleteMessage(message: Message) {
    confirm('Удалить сообщение?', 'Оно исчезнет у всех участников чата.', async () => {
      await api('/messages/' + message.id, 'DELETE'); queueSync(true);
    });
  }
</script>

{#snippet brand()}
  <span class="brand-mark"><MessageCircle size={23} strokeWidth={2.2} fill="currentColor" /><span></span></span>
  <span>Чат</span>
{/snippet}

{#snippet chatNotice()}
  {#if notice}
    <div class="chat-notice" role="status">
      <button onclick={()=>openChat(notice!.id)}>Новое сообщение · {notice.title}</button>
      <button class="icon" aria-label="Закрыть уведомление" onclick={()=>notice=undefined}><X size={15}/></button>
    </div>
  {/if}
{/snippet}

{#if starting}
  <main class="boot"><div class="brand">{@render brand()}</div><p>Загрузка…</p></main>
{:else if !user}
  <main class="auth">
    <section class="auth-form">
      <div class="brand">{@render brand()}</div>
      <div class="auth-copy">
        <h1>{registering ? 'Создать аккаунт' : 'Вход в Чат'}</h1>
        <p>{registering ? 'Выберите логин, по которому вас смогут найти.' : 'Войдите, чтобы продолжить переписку.'}</p>
      </div>
      <form onsubmit={authenticate}>
        {#if registering}<label>Отображаемое имя<input bind:value={name} maxlength="80" autocomplete="name" placeholder="Например, Анна" /></label>{/if}
        <label>Логин<input bind:value={login} required autocomplete="username" minlength="3" maxlength={registering?32:254} pattern={registering?'[A-Za-z0-9_]+':undefined} placeholder={registering?'Ваш логин':'Логин или email'} autocapitalize="none" /></label>
        <label>Пароль<input bind:value={password} required minlength="8" type="password" maxlength="256" autocomplete={registering ? 'new-password' : 'current-password'} placeholder="Ваш пароль" /></label>
        {#if authError}<p class="error" role="alert">{authError}</p>{/if}
        <button class="primary auth-submit" disabled={authBusy}>{authBusy ? 'Подождите…' : registering ? 'Зарегистрироваться' : 'Войти'} <ArrowRight size={17} /></button>
      </form>
      <button class="text-button auth-switch" onclick={() => { registering = !registering; authError = ''; }}>
        {registering ? 'Уже есть аккаунт? Войти' : 'Создать аккаунт'}
      </button>
    </section>
    <div class="auth-art" aria-hidden="true"><div class="art-grid"></div><div class="orbit first"></div><div class="orbit second"></div><div class="art-bubble one"><MessageCircle size={64} /></div><div class="art-bubble two"><span></span><span></span><span></span></div></div>
  </main>
{:else}
  <main class:in-thread={activeId !== null} class:with-details={detailsOpen && !!active} class="workspace">
    <aside class="sidebar">
      <div class="sidebar-brand">
        <h1 aria-label="Переписка">Чат</h1>
        <div class="sidebar-actions">
          <button class="icon add-group" aria-label="Создать группу" title="Создать группу или канал" onclick={() => openPanel('create')}><Plus size={20} /></button>
          <button class="icon" aria-label={theme==='light'?'Тёмная тема':'Светлая тема'} onclick={toggleTheme}>{#if theme==='light'}<Moon size={18}/>{:else}<Sun size={18}/>{/if}</button>
          <button class="icon" aria-label="Настройки профиля" title="Настройки профиля" onclick={() => openPanel('profile', user!.name)}><Settings2 size={18} /></button>
        </div>
      </div>
      <label class="search">
        <Search size={17} /><input aria-label="Поиск по логину" bind:value={query} placeholder="Поиск по логину" autocapitalize="none" />
        {#if query}<button class="icon clear-search" aria-label="Очистить поиск" onclick={() => query = ''}><X size={15} /></button>{/if}
      </label>
      <div class="folder-tabs" role="group" aria-label="Тип чата">
        {#each chatKinds as kind (kind.id)}
          <button aria-pressed={chatFilter===kind.id} onclick={()=>chatFilter=kind.id}>{kind.label}</button>
        {/each}
      </div>
      <div class="tool-buttons sidebar-tools">
        <button class="text-button" onclick={()=>openTool('search')}>Поиск сообщений</button>
        <button class="text-button" onclick={()=>openTool('discover')}>Публичные</button>
        <button class="text-button" onclick={()=>openTool('invite')}>Приглашение</button>
      </div>
      <div class="tool-buttons sidebar-tools">
        <select aria-label="Папка чатов" bind:value={selectedFolder}><option value={0}>Все чаты</option>{#each folders as folder (folder.id)}<option value={folder.id}>{folder.title}</option>{/each}</select>
        <button class="text-button" onclick={()=>openTool('folders')}>Личные папки</button>
      </div>
      {#if !active}{@render chatNotice()}{/if}
      <div class="chat-scroll">
        {#if query.trim()}
          {#each chats.filter(chat=>chat.title.toLowerCase().includes(query.trim().toLowerCase())) as match (match.id)}
            <button class="chat-item" onclick={()=>{choose(match);query=''}}>{match.title}</button>
          {/each}
          <div class="list-label">Пользователи</div>
          {#each people as person (person.id)}
            <button class="chat-item" onclick={() => startPrivate(person)}>
              <span class={'avatar ' + color(person.id)}>{initials(person.name)}</span><span class="chat-info"><strong>{person.name}</strong><small>@{person.login}</small></span><ArrowRight size={16} />
            </button>
          {:else}<p class="list-empty">{searchError || (searching ? 'Поиск…' : 'Пользователи не найдены')}</p>{/each}
        {:else}
          {#each visibleChats as chat (chat.id)}
            <button class:selected={activeId === chat.id} class="chat-item" aria-current={activeId === chat.id ? 'true' : undefined} onclick={() => choose(chat)}>
              <Avatar id={chat.id} title={chat.title} avatar={chat.avatar_id}/>
              <span class="chat-info"><strong>{chat.title}</strong><small>{chat.preview || 'Нет сообщений'}</small></span>
              <span class="chat-side">
                {#if chat.latest_at}<time datetime={chat.latest_at}>{shortDate(chat.latest_at)}</time>{/if}
                <span class="chat-indicators">
                  {#if chat.muted}<BellOff size={12} aria-label="Уведомления отключены"/>{/if}
                  {#if chat.pinned}<Pin size={12} aria-label="Закреплённый чат"/>{/if}
                  {#if chat.unread}<span class="unread" aria-label={chat.unread + ' непрочитанных'}>{chat.unread > 99 ? '99+' : chat.unread}</span>{/if}
                </span>
              </span>
            </button>
          {:else}<p class="list-empty">{selectedFolder||chatFilter!=='all'?'Здесь пока нет чатов.':'Найдите собеседника по логину или создайте группу.'}</p>{/each}
        {/if}
      </div>
      <button class="profile-foot" onclick={() => openPanel('profile', user!.name)}>
        <Avatar id={user.id} title={user.name} avatar={myAvatar} small/><span><strong>{user.name}</strong><small>@{user.login}</small></span><ChevronDown size={16} />
      </button>
    </aside>
    <section class="thread" aria-label="Переписка">
      {#if active}
        <header class="thread-head">
          <button class="icon back" aria-label="Назад к чатам" onclick={back}><ArrowLeft size={23} /></button>
          <Avatar id={active.id} title={active.title} avatar={active.avatar_id}/>
          <div><h2>{threadId?'Комментарии':active.title}</h2><p class:typing={typingUser}>{typingUser?'Печатает…':active.kind==='private'?'Личный диалог':active.kind==='channel'?'Канал':active.public?'Публичная группа':'Закрытая группа'}</p></div>
          {#if active.peer_id}<button class="icon subtle" aria-label="Карточка собеседника" onclick={()=>openTool('contact',active?.peer_id??undefined)}><Users size={20}/></button>
          {:else if !threadId}<button class="icon members-button subtle" aria-label="Участники" title="Участники" onclick={showMembers}><Users size={21} /></button>{/if}
          <button class="icon subtle" aria-label="Поиск в чате" onclick={()=>openTool('search',undefined,undefined,'chat')}><Search size={20}/></button>
          <button class="icon subtle" aria-label="Настройки чата" onclick={()=>openTool('settings')}><Settings2 size={20}/></button>
          <button class="icon subtle" aria-label="Информация о чате" aria-expanded={detailsOpen} bind:this={detailsToggle} onclick={()=>toggleDetails(!detailsOpen)}><PanelRight size={19}/></button>
        </header>
        <div class="tool-buttons thread-tools">
          {#if threadId}<button class="text-button" onclick={back}>К каналу</button>{/if}
          <button class="text-button" onclick={()=>openTool('pins')}>Закрепы</button>
          <button class="text-button" onclick={()=>openTool('gallery')}>Вложения</button>
          {#if active.kind!=='private'&&!threadId}<button class="text-button" onclick={()=>openTool('invite')}>Приглашения</button>{/if}
        </div>
        {@render chatNotice()}
        {#if displayPin}<div class="pin-bar"><button class="result" onclick={()=>jumpTo(displayPin!.id)}><small>{displayPin.personal?'Только для меня':'Закреплённое сообщение'}</small><strong>{displayPin.text}</strong></button>
          <button class="text-button" aria-label="Следующий закреп" onclick={()=>pinIndex=(pinIndex+1)%pins.length}>{pinIndex+1}/{pins.length} →</button></div>{/if}
        {#if !connection}<div class="connection" role="status"><span></span> {offline?'Офлайн · сохранённая история':'Восстанавливаем соединение…'}</div>{/if}
        <div class="feed" bind:this={viewport} onscroll={threadScroll}>
          <div class="feed-inner" bind:this={feedContent}>
            {#if older}<button class="earlier" disabled={paging} onclick={previousPage}>{paging ? 'Загрузка…' : 'Предыдущие сообщения'}</button>{/if}
            {#if loading}<p class="thread-status">Загрузка сообщений…</p>{/if}
            {#if threadError}<div class="thread-status"><p class="error">{threadError}</p><button class="text-button" onclick={() => queueSync(true)}>Повторить</button></div>{/if}
            {#each messages as message, index (message.id)}
              {#if index === 0 || day(message.created_at) !== day(messages[index - 1].created_at)}<div class="day"><span>{day(message.created_at)}</span></div>{/if}
              <MessageItem message={{...message,author:myContacts.find(person=>person.id===message.sender_id)?.alias||message.author,reply:message.reply?{...message.reply,author:myContacts.find(person=>person.id===message.reply?.sender_id)?.alias||message.reply.author}:null}} mine={message.sender_id === user.id} read={message.seq <= active.peer_read_seq} delivered={message.seq<=active.peer_delivered_seq} group={active.kind!=='private'} comments={active.kind==='channel'}
                reactions={reactions.filter(vote=>vote.message_id===message.id)} onAction={(action,emoji,mine)=>messageAction(message,action,emoji,mine)}
                onReply={() => setReply(message)} onEdit={() => editDraft(message)} onDelete={() => deleteMessage(message)}
                onQuote={jumpTo} onInvite={openInvitation} onImage={src => { image = src; openPanel('image'); }} />
            {:else}
              {#if !loading && !threadError}<div class="thread-status empty-feed"><span class="empty-icon"><MessageCircle size={24} /></span><strong>Начните переписку</strong><p>Отправьте первое сообщение.</p></div>{/if}
            {/each}
          </div>
        </div>
        {#if !pinned}<button class="icon newest" aria-label="К последним сообщениям" onclick={goBottom}><ArrowDown size={20} /></button>{/if}
        {#if draft && !offline && (active.kind!=='channel' || active.role!=='member')}
          <form class="composer" onsubmit={send}>
            {#if draft.reply || draft.edit}
              <div class="draft-detail"><div><strong>{draft.edit ? 'Редактирование' : 'Ответ для ' + draft.reply?.author}</strong><span>{draft.edit?.text || draft.reply?.text || draft.reply?.file?.name || 'Вложение'}</span></div>
                <button class="icon" type="button" aria-label="Отменить действие" disabled={draft.busy} onclick={() => {
                  if (!draft || !activeId) return;
                  if (draft.edit) drafts[activeId] = blank();
                  else { draft.reply = undefined; draft.key = undefined; }
                }}><X size={17} /></button>
              </div>
            {/if}
            {#if draft.files?.length}
              <div class="draft-files" role="group" aria-label="Выбранные вложения">
                {#each draft.files as file,index}
                  <div class="draft-detail"><Paperclip size={17}/><div><strong title={file.source.name}>{file.source.name}</strong><span>{size(file.source.size)}</span></div>
                  <button class="icon" type="button" aria-label="Убрать вложение" disabled={draft.busy} onclick={()=>{if(draft){draft.files?.splice(index,1);draft.key=undefined}}}><X size={17}/></button></div>
                {/each}
              </div>
            {/if}
            {#if draft.progress >= 0}<progress aria-label="Ход загрузки" max="1" value={draft.progress}></progress>{/if}
            {#if draft.err}<p class="error" role="alert">{draft.err} <button type="button" class="text-button" onclick={() => send()}>Повторить</button></p>{/if}
            <div class="compose-row">
              <input type="file" aria-label="Выбрать вложение" multiple accept="image/*,audio/*,video/*,application/pdf,.docx,.xlsx,.pptx,.txt" bind:this={picker} onchange={setFile} hidden />
              <button class="icon attach" type="button" title="Прикрепить файл" aria-label="Прикрепить файл" disabled={draft.busy || !!draft.edit} onclick={() => picker?.click()}><Paperclip size={21} /></button>
              <textarea rows="1" aria-label="Сообщение" placeholder="Напишите сообщение…" bind:this={input} bind:value={draft.text} disabled={draft.busy} oninput={() => { if (draft) draft.key = undefined; typing(); }} onkeydown={composerKey}></textarea>
              <button class="icon send" aria-label={draft.edit ? 'Сохранить правку' : 'Отправить'} disabled={draft.busy || (!draft.text.trim() && !draft.files?.length && !draft.edit?.files?.length && !draft.edit?.file)}>
                {#if draft.edit}<Check size={21} />{:else}<Send size={20} />{/if}
              </button>
            </div>
          </form>
        {/if}
      {:else}
        <div class="no-thread">
          <div class="empty-icon"><MessageCircle size={31} strokeWidth={1.6} /></div>
          <h2>Откройте чат</h2><p>Выберите переписку или найдите собеседника по логину.</p>
          {#if !connection}<span class="empty-connection"><span></span> Подключение…</span>{/if}
        </div>
      {/if}
    </section>
    {#if detailsOpen && active}
      <aside class="chat-details" aria-label="Информация о чате">
        <header class="details-head"><h2>Информация о чате</h2><button class="icon" aria-label="Закрыть информацию о чате" bind:this={detailsClose} onclick={()=>toggleDetails(false)}><X size={20}/></button></header>
        <div class="details-scroll">
          <div class="details-profile">
            <Avatar id={active.id} title={active.title} avatar={active.avatar_id}/>
            <strong>{active.title}</strong>
            <p>{active.description || (active.kind==='private'?'Личный диалог':active.kind==='channel'?'Канал':active.public?'Публичная группа':'Закрытая группа')}</p>
          </div>
          {#if active.peer_id}
            <button onclick={()=>openTool('contact',active?.peer_id??undefined)}><Users size={17}/> Профиль собеседника</button>
          {:else if !threadId}
            <button onclick={showMembers}><Users size={17}/> Состав чата</button>
          {/if}
          <button onclick={()=>openTool('pins')}><Pin size={17}/> Закреплённые сообщения</button>
          <button onclick={()=>openTool('gallery')}><Paperclip size={17}/> Галерея вложений</button>
          <button onclick={()=>openTool('settings')}>{#if active.muted}<BellOff size={17}/>{:else}<Bell size={17}/>{/if} {active.muted?'Уведомления отключены':'Уведомления включены'}</button>
        </div>
      </aside>
    {/if}
  </main>
{/if}

{#if panel}
  <dialog class:image-dialog={panel === 'image'} use:modal oncancel={event => { event.preventDefault(); closePanel(); }} aria-label={
    panel === 'profile' ? 'Настройки профиля' : panel === 'create' ? 'Новая группа' : panel === 'members' ? 'Участники' : panel === 'image' ? 'Изображение' : confirmTitle}>
    <div class="dialog-head">
      <h2>{panel === 'profile' ? 'Настройки профиля' : panel === 'create' ? 'Новая группа' : panel === 'members' ? 'Участники' : panel === 'image' ? 'Изображение' : confirmTitle}</h2>
      <button class="icon" aria-label="Закрыть" onclick={closePanel}><X size={20} /></button>
    </div>
    {#if panel === 'profile'}
      <form onsubmit={event => { event.preventDefault(); void panelAction(async () => { user = await api<User>('/users/me', 'PATCH', { name: value }); queueSync(true); }); }}>
        <label>Отображаемое имя<input required maxlength="80" bind:value /></label>
        <p class="muted">@{user?.login}</p>
        <button class="primary" disabled={panelBusy}>Сохранить</button>
      </form>
      <button class="text-button" onclick={()=>openTool('account')}>Аккаунт и устройства</button>
      <button class="danger logout" disabled={panelBusy} onclick={logout}><LogOut size={17} /> Выйти</button>
    {:else if panel === 'create'}
      <form onsubmit={event => { event.preventDefault(); void panelAction(createGroup); }}>
        <label>Тип<select bind:value={roomKind}><option value="group">Группа</option><option value="channel">Канал</option></select></label>
        <label>Название<input required maxlength="80" bind:value placeholder="Введите название" /></label>
        <label>Описание<textarea bind:value={roomDescription}></textarea></label>
        <label class="checkbox"><input type="checkbox" bind:checked={roomPublic}/> Публичный чат</label>
        <button class="primary" disabled={panelBusy}>{roomKind==='channel'?'Создать канал':'Создать группу'}</button>
      </form>
    {:else if panel === 'members'}
      {#if active?.role !== 'member'}
        <label class="search"><Search size={17} /><input aria-label="Добавить по логину" placeholder="Добавить по логину" bind:value={groupQuery} /></label>
        {#each groupPeople.filter(person => !members.some(member => member.id === person.id)) as person (person.id)}
          <div class="member-row"><span><strong>{person.name}</strong><small>@{person.login}</small></span><button class="text-button" disabled={panelBusy} onclick={() => manageMember(person, false)}>Добавить</button></div>
        {/each}
      {/if}
      <div class="member-list">
        {#each members as member (member.id)}
          <div class="roster-row">
            <button class="roster-person" aria-label={'Карточка '+member.name} onclick={()=>openTool('contact',member.id)}>
              <Avatar id={member.id} title={member.name} small/>
              <span class="roster-identity">
                <strong title={member.name}>{member.name}</strong>
                <small title={'@'+member.login}>@{member.login}</small>
              </span>
            </button>
            <span class="roster-role">{memberRoles[member.role]}</span>
            {#if member.role !== 'owner' && active?.role === 'owner'}
              <button class="icon roster-toggle" aria-label={'Управление участником '+member.name}
                aria-expanded={memberActions === member.id} aria-controls={'member-actions-'+member.id}
                onclick={()=>memberActions=memberActions===member.id?null:member.id}><MoreHorizontal size={19}/></button>
              <div class="roster-actions" id={'member-actions-'+member.id} hidden={memberActions !== member.id}>
                <button disabled={panelBusy} onclick={()=>void panelAction(async()=>{await api('/chats/'+activeId+'/members/'+member.id,'PATCH',{role:member.role==='admin'?'member':'admin'});if(activeId)await refreshMembers(activeId);memberActions=null},false)}>{member.role==='admin'?'Снять администратора':'Назначить администратором'}</button>
                <button disabled={panelBusy} onclick={()=>confirm('Передать владение?',member.name,async()=>{await api('/chats/'+activeId+'/members/'+member.id,'PATCH',{role:'owner'});queueSync()})}>Передать владение</button>
                <button class="danger" disabled={panelBusy} aria-label={'Исключить '+member.login} onclick={()=>manageMember(member,true)}>Исключить</button>
              </div>
            {/if}
          </div>
        {/each}
      </div>
      {#if active}<button class="danger logout" onclick={() => active && removeGroup(active)}>{active.role === 'owner' ? 'Удалить группу' : 'Покинуть группу'}</button>{/if}
    {:else if panel === 'confirm'}
      <p class="muted">{confirmText}</p>
      <div class="dialog-actions"><button class="text-button" onclick={closePanel}>Отмена</button><button class="primary destructive" disabled={panelBusy} onclick={() => panelAction(confirmAction)}>Подтвердить</button></div>
    {:else}<img src={image} alt="Изображение из чата" />{/if}
    {#if panelError}<p class="error" role="alert">{panelError}</p>{/if}
  </dialog>
{/if}
{#if toast}<div class="toast" role="status">{toast}</div>{/if}
{#if tool && user}
  {#key tool+'-'+(toolMessage?.id??0)+'-'+(toolTarget??0)+'-'+toolScope}
    <ChatTools {tool} account={user} chat={active} message={toolMessage} target={toolTarget} {chats} {folders} {theme} scope={toolScope}
      onOpen={choose} onJump={jumpHit} onSync={()=>{void refreshPersonal();queueSync(true)}} onClose={()=>tool=undefined} onTheme={toggleTheme}/>
  {/key}
{/if}
