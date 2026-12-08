<script lang="ts">
 import {untrack} from 'svelte';
 import {api,ApiError,service,explain,copyInviteLink,resumeUpload,type Attachment,type Chat,type Message,type User} from './api';
 import AttachmentView from './AttachmentView.svelte';
 import Avatar from './Avatar.svelte';
 import {Capacitor} from '@capacitor/core';
 import {enablePush} from './push';
 import {inviteToken} from './ui';
 export type Tool='account'|'contact'|'settings'|'folders'|'discover'|'invite'|'search'|'pins'|'reaction'|'pin'|'forward'|'receipts'|'gallery';
 export type Hit={id:number;chat_id:number;seq:number;author:string;text:string;personal:boolean;thread_id?:number|null};
 export type Folder={id:number;title:string;position:number};
 type Profile=User & {email?:string;avatar_id?:number;last_seen_at?:string;online:boolean};
 type Contact=User & {alias:string;blocked:boolean;saved:boolean};
 type Device={id:number;label:string;current:boolean;created_at:string|null;expires_at:string};
 type Room=Pick<Chat,'id'|'kind'|'title'|'description'|'avatar_id'>;
 let {tool,account,chat,message,target,chats,folders,onOpen,onJump,onSync,onClose,onTheme,theme,scope=''}:{
  tool:Tool;account:User;chat?:Chat;message?:Message;target?:number;chats:Chat[];folders:Folder[];
  onOpen:(c:Chat)=>void;onJump:(m:Hit)=>void;onSync:()=>void;onClose:()=>void;onTheme:()=>void;theme:string;scope?:string;
 }=$props();
 let error=$state(''), busy=$state(false), info=$state(''), search=$state(''), contextOnly=$state(false);
 let results=$state<Hit[]>([]), rooms=$state<Room[]>([]), contents=$state<Attachment[]>([]);
 let profile=$state<Profile>(), alias=$state(''), saved=$state(false), blocked=$state(false);
 let email=$state(''), password=$state(''), current=$state(''), devices=$state<Device[]>([]);
 let title=$state(''), description=$state(''), isPublic=$state(false), timer=$state(0), folderId=$state(0);
 let invitation=$state(''), preview=$state<Room>(), confirmed=$state(false);
 let createdInvite=$state(''), copyStatus=$state(''), inviteInput=$state<HTMLInputElement>();
 let receipts=$state<{id:number;name:string;delivered:boolean;read:boolean}[]>([]);
 const selectedInvite=$derived(inviteToken(invitation));
 const chatId=$derived(chat?.id);
 const contactId=$derived(target??chat?.peer_id);
 const clearedHistories=$derived(chats.filter(item=>item.history_cleared_seq).map(item=>item.id+':'+item.history_cleared_seq).sort().join(','));
 const chatPath=()=>'/chats/'+chat?.id;
 const msgPath=()=>'/messages/'+message?.id;
 const emojis=['👍','❤️','😂','😮','😢','🔥','🎉'];
 const label:Record<Tool,string>={account:'Аккаунт и устройства',contact:'Карточка пользователя',settings:'Настройки чата',
  folders:'Личные папки',discover:'Публичные чаты',invite:'Приглашения',search:'Поиск по переписке',
  pins:'Закреплённые сообщения',reaction:'Реакция',pin:'Закрепить сообщение',forward:'Переслать сообщение',receipts:'Доставка сообщения',gallery:'Вложения'};
 async function run(fn:()=>Promise<unknown>, feedback='', sync?:()=>void){
  if(busy)return;busy=true;error='';info='';
  try{await fn();info=feedback;sync?.()}catch(reason){error=explain(reason)}finally{busy=false}
 }
 function action(fn:()=>Promise<unknown>, feedback=''){return run(fn,feedback,onSync)}
 async function loadProfile(id:number){return api<Profile>('/users/'+id+'/profile')}
 $effect(()=>{
  const mode=tool;
  if(mode==='settings' && chat){title=chat.title;description=chat.description;isPublic=chat.public;timer=chat.disappearing_seconds;folderId=chat.folder_id??0}
  if(mode==='search')contextOnly=scope==='chat' && !!chatId;
  if(mode==='account'){
   const id=account.id;
   void untrack(()=>run(async()=>{
    profile=await loadProfile(id);email=profile.email??'';devices=await api<Device[]>('/sessions');
   }));
  }
  if(mode==='contact'){
   const id=contactId;
   if(id)void untrack(()=>run(async()=>{
    const [card,contacts]=await Promise.all([loadProfile(id),api<Contact[]>('/contacts')]);
    const contact=contacts.find(c=>c.id===id);
    profile=card;alias=contact?.alias??'';saved=contact?.saved??false;blocked=contact?.blocked??false;
   }));
  }
  if(mode==='gallery'){
   const id=chatId;
   if(id)void untrack(()=>run(async()=>contents=await api<Attachment[]>('/chats/'+id+'/gallery')));
  }
  if(mode==='receipts' && message)void untrack(()=>run(async()=>receipts=await api<typeof receipts>(msgPath()+'/receipts')));
 });
 $effect(()=>{
  if(tool!=='invite')return;
  const link=scope;
  invitation=link;
  preview=undefined;
  createdInvite='';
  copyStatus='';
  const token=inviteToken(link);
  if(!token)return;
  let active=true;
  void untrack(()=>previewInvitation(token,()=>active,true));
  return ()=>{active=false};
 });
 $effect(()=>{
  const mode=tool,term=search.trim(),id=chatId,local=contextOnly;
  if(mode!=='search' && mode!=='pins' && mode!=='discover')return;
  if(mode==='search' || mode==='pins'){
   // A clear changes search results even when the query stays the same.
   void clearedHistories;
  }
  let alive=true;
  const job=setTimeout(async()=>{
   try{
    if(mode==='discover'){
     const list=await api<Room[]>('/chats/discover?q='+encodeURIComponent(term));if(alive)rooms=list;
    }else{
     const path=mode==='pins'?'/chats/'+id+'/pins?q=':'/messages/search?q=';
     const list=mode==='search'&&!term?[]:await api<Hit[]>(path+encodeURIComponent(term)+(mode==='search'&&local&&id?'&chat_id='+id:''));
     if(alive)results=list;
    }
   }catch(reason){if(alive)error=explain(reason)}
  },200);
  return ()=>{alive=false;clearTimeout(job)};
 });
 async function avatar(event:Event,owner:boolean){
  const file=(event.currentTarget as HTMLInputElement).files?.[0];if(!file)return;
  await action(async()=>{
   const item=await resumeUpload(file,undefined,()=>{});
   await api(owner?'/users/me/settings':chatPath()+'/details','PATCH',{avatar_id:item.id});
   if(owner)profile=await loadProfile(account.id);
  },'Аватар сохранён');
 }
 async function copyInvitation(link:string, selectOnFailure=false){
  const copied=await copyInviteLink(link);
  if(invitation!==link || createdInvite!==link)return;
  copyStatus=copied?'Ссылка скопирована':selectOnFailure?'Выделенную ссылку можно скопировать вручную':'Ссылка готова к копированию';
  if(!copied && selectOnFailure){
   inviteInput?.focus();
   inviteInput?.select();
  }
 }
 async function createInvitation(){
  const out=await api<{token:string}>(chatPath()+'/invitations','POST');
  const url=new URL('/',service);
  url.hash='invite='+out.token;
  preview=undefined;
  createdInvite=invitation=url.href;
  copyStatus='';
  await copyInvitation(url.href);
 }
 async function revokeInvitations(){
  await api(chatPath()+'/invitations','DELETE');
  invitation=createdInvite=copyStatus='';
  preview=undefined;
 }
 function inviteError(reason:unknown){
  return reason instanceof ApiError && reason.status===404 ? 'Приглашение недействительно или истекло' : explain(reason);
 }
 async function previewInvitation(token:string, active=()=>true, openExisting=false){
  if(busy)return;
  busy=true;
  error='';
  preview=undefined;
  try{
   const room=await api<Room>('/invitations/'+token);
   if(!active() || token!==selectedInvite)return;
   const existing=openExisting ? chats.find(item=>item.id===room.id) : undefined;
   if(existing){onOpen(existing);onClose()}
   else preview=room;
  }catch(reason){
   if(active() && token===selectedInvite)error=inviteError(reason);
  }finally{if(active())busy=false}
 }
 async function joinInvitation(token:string){
  if(busy)return;
  busy=true;
  error='';
  try{
   onOpen(await api<Chat>('/invitations/'+token,'POST'));
   onClose();
   onSync();
  }catch(reason){error=inviteError(reason)}finally{busy=false}
 }
 function modal(node:HTMLDialogElement){node.showModal()}
</script>
<dialog use:modal aria-label={label[tool]} oncancel={e=>{e.preventDefault();onClose()}}>
 <div class="dialog-head"><h2>{label[tool]}</h2><button class="icon" aria-label="Закрыть" onclick={onClose}>×</button></div>
 {#if tool==='account'}
  {#if profile}<Avatar id={profile.id} title={profile.name} avatar={profile.avatar_id}/>{/if}
  <label class="tool-field">Аватар<input type="file" accept="image/*" onchange={e=>avatar(e,true)} /></label>
  <form onsubmit={e=>{e.preventDefault();void action(()=>api('/users/me/settings','PATCH',{email}),'Email сохранён')}}>
   <label>Email для входа<input type="email" bind:value={email}/></label>
   <button class="primary" disabled={busy}>Сохранить email</button>
  </form>
  <form class="tool-section" onsubmit={e=>{e.preventDefault();void action(async()=>{await api('/users/me/password','POST',{current,password});current='';password=''},'Пароль изменён')}}>
   <label>Текущий пароль<input required type="password" bind:value={current} autocomplete="current-password"/></label>
   <label>Новый пароль<input required minlength="8" type="password" bind:value={password} autocomplete="new-password"/></label>
   <button class="primary" disabled={busy}>Сменить пароль</button>
  </form>
  <h3>Активные сессии</h3>
  {#each devices as device (device.id)}
   <div class="member-row"><span><strong>{device.current?'Этот сеанс':device.label}</strong><small>До {new Date(device.expires_at).toLocaleDateString('ru')}</small></span>
    {#if !device.current}<button disabled={busy} class="text-button" onclick={()=>action(async()=>{await api('/sessions/'+device.id,'DELETE');devices=await api<Device[]>('/sessions')})}>Завершить</button>{/if}
   </div>
  {/each}
  {#if devices.some(d=>!d.current)}<button class="text-button" disabled={busy} onclick={()=>action(async()=>{await api('/sessions','DELETE');devices=await api<Device[]>('/sessions')})}>Завершить остальные сеансы</button>{/if}
  {#if Capacitor.getPlatform()==='android' || ('Notification' in window && 'serviceWorker' in navigator)}
    <p><button class="text-button" onclick={async()=>{error='';try{info=await enablePush()}catch(reason){error=explain(reason)}}}>Разрешить уведомления</button></p>
  {/if}
  <p><button class="text-button" onclick={onTheme}>{theme==='light'?'Тёмная тема':'Светлая тема'}</button></p>
 {:else if tool==='contact' && profile}
  <Avatar id={profile.id} title={profile.name} avatar={profile.avatar_id}/>
  <h3 class="profile-name">{profile.name}</h3>
  <p>@{profile.login} · {profile.online?'В сети':profile.last_seen_at?'Был(а) '+new Date(profile.last_seen_at).toLocaleString('ru'):'Время активности недоступно'}</p>
  {#if profile.id!==account.id}
   <form onsubmit={e=>{e.preventDefault();const id=profile!.id;void action(async()=>{await api('/contacts/'+id,'PUT',{alias});saved=true;profile=await loadProfile(id)},'Контакт сохранён')}}>
    <label>Личное имя<input maxlength="80" bind:value={alias}/></label>
    <button class="primary" disabled={busy}>{saved?'Сохранить имя':'Добавить в контакты'}</button>
   </form>
   {#if saved}<button class="text-button" disabled={busy} onclick={()=>action(async()=>{const id=profile!.id;await api('/contacts/'+id,'DELETE');saved=false;alias='';profile=await loadProfile(id)})}>Удалить контакт</button>{/if}
   <button class="text-button danger" disabled={busy} onclick={()=>action(async()=>{await api('/blocks/'+profile!.id,blocked?'DELETE':'PUT');blocked=!blocked})}>{blocked?'Разблокировать':'Заблокировать'}</button>
  {/if}
 {:else if tool==='settings' && chat}
  <form onsubmit={e=>{e.preventDefault();void action(async()=>{await api(chatPath()+'/settings','PATCH',{folder_id:folderId})},'Папка сохранена')}}>
   <label>Личная папка<select bind:value={folderId}><option value={0}>Без папки</option>{#each folders as folder (folder.id)}<option value={folder.id}>{folder.title}</option>{/each}</select></label>
   <button class="primary" disabled={busy}>Сохранить папку</button>
  </form>
  <div class="tool-buttons">
   <button class="text-button" disabled={busy} onclick={()=>action(()=>api(chatPath()+'/settings','PATCH',{pinned:!chat!.pinned}))}>{chat.pinned?'Открепить чат':'Закрепить чат'}</button>
   <button class="text-button" disabled={busy} onclick={()=>action(()=>api(chatPath()+'/settings','PATCH',{muted:!chat!.muted}))}>{chat.muted?'Включить уведомления':'Отключить уведомления'}</button>
  </div>
  {#if chat.kind==='private'||chat.role!=='member'}
   <form class="tool-section" onsubmit={e=>{e.preventDefault();void action(()=>api(chatPath()+'/details','PATCH',chat?.kind==='private'?{disappearing_seconds:timer}:{title,description,public:isPublic,disappearing_seconds:timer}),'Настройки сохранены')}}>
    {#if chat.kind!=='private'}
     <label>Название<input bind:value={title}/></label><label>Описание<textarea bind:value={description}></textarea></label>
     <label class="checkbox"><input type="checkbox" bind:checked={isPublic}/> Публичный чат</label>
     <label>Аватар<input type="file" accept="image/*" onchange={e=>avatar(e,false)}/></label>
    {/if}
    <label>Исчезновение новых сообщений, секунд<input type="number" min="0" max="2592000" bind:value={timer}/></label>
    <button class="primary" disabled={busy}>Сохранить настройки</button>
   </form>
  {/if}
  {#if chat.kind==='private'||chat.role==='owner'}
   {#if confirmed}
    <p class="muted">Вся история исчезнет у всех участников.{chat.kind==='channel'?' Комментарии к постам тоже будут удалены.':''}</p>
    <button class="text-button danger" disabled={busy} onclick={()=>action(async()=>{await api(chatPath()+'/history','DELETE',{confirm:true});onClose()})}>Подтвердить очистку у всех</button>
   {:else}<button class="text-button danger" onclick={()=>confirmed=true}>Очистить историю у всех</button>{/if}
  {/if}
 {:else if tool==='folders'}
  <form onsubmit={e=>{e.preventDefault();void action(async()=>{await api('/folders','POST',{title,position:folders.length});title=''})}}>
   <label>Название папки<input bind:value={title} required maxlength="80"/></label><button class="primary" disabled={busy}>Создать папку</button>
  </form>
  {#each folders as folder,index (folder.id)}
   <div class="member-row"><span>{folder.title}</span>
    <button class="text-button" disabled={busy||index===0} aria-label={'Поднять '+folder.title} onclick={()=>action(async()=>{
     const before=folders[index-1], base=index-1;
     await api('/folders/'+folder.id,'PATCH',{title:folder.title,position:base});
     await api('/folders/'+before.id,'PATCH',{title:before.title,position:base+1});
    })}>↑</button>
    <button class="text-button" disabled={busy} onclick={()=>action(()=>api('/folders/'+folder.id,'DELETE'))}>Удалить</button>
   </div>
  {/each}
 {:else if tool==='discover'}
  <label class="tool-field">Поиск публичных групп и каналов<input bind:value={search}/></label>
  {#each rooms as room (room.id)}
   <div class="member-row"><Avatar id={room.id} title={room.title} avatar={room.avatar_id} small/><span><strong>{room.title}</strong><small>{room.description||room.kind}</small></span>
    <button class="text-button" disabled={busy} onclick={()=>action(async()=>{onOpen(await api<Chat>('/chats/'+room.id+'/join','POST'));onClose()})}>Вступить</button>
   </div>
  {/each}
 {:else if tool==='invite'}
  {#if !scope && chat && chat.kind!=='private' && chat.role!=='member'}
   <div class="tool-buttons">
    <button class="text-button" disabled={busy} onclick={()=>action(createInvitation,'Ссылка действует 7 дней')}>Создать ссылку</button>
    <button class="text-button danger" disabled={busy} onclick={()=>action(revokeInvitations,'Все ссылки чата отозваны')}>Отозвать ссылки</button>
   </div>
  {/if}
  <label class="tool-field">Ссылка или код<input bind:this={inviteInput} bind:value={invitation} oninput={()=>{preview=undefined;copyStatus=''}}/></label>
  <div class="tool-buttons">
   {#if createdInvite && invitation===createdInvite}
    <button class="primary" disabled={busy} onclick={()=>copyInvitation(createdInvite,true)}>Скопировать ссылку</button>
   {/if}
   <button class="primary" disabled={busy||!selectedInvite} onclick={()=>previewInvitation(selectedInvite)}>Предпросмотр</button>
  </div>
  <div class="muted" role="status">{copyStatus}</div>
  {#if preview}<div class="member-row"><span><strong>{preview.title}</strong><small>{preview.description}</small></span>
   <button class="text-button" disabled={busy||!selectedInvite} onclick={()=>joinInvitation(selectedInvite)}>Вступить</button></div>{/if}
 {:else if tool==='search'||tool==='pins'}
  <label class="tool-field">{tool==='pins'?'Поиск по закрепам':'Текст сообщения'}<input bind:value={search}/></label>
  {#if tool==='search'&&chat}<label class="checkbox"><input type="checkbox" bind:checked={contextOnly}/> Только текущий чат</label>{/if}
  {#each results as hit (hit.id+'-'+hit.personal)}
   <div class="member-row">
    <button class="result" onclick={()=>{onClose();onJump(hit)}}><strong>{hit.author}</strong><small>{hit.text}</small>{#if hit.personal}<small>Только для меня</small>{/if}</button>
    {#if tool==='pins'}<button class="text-button" disabled={busy} onclick={()=>action(async()=>{await api('/messages/'+hit.id+'/pin?scope='+(hit.personal?'personal':'shared'),'DELETE');results=results.filter(item=>item.id!==hit.id||item.personal!==hit.personal)})}>Открепить</button>{/if}
   </div>
  {:else}<p class="muted">{tool==='search'&&!search?'Введите поисковый запрос':'Совпадений нет'}</p>{/each}
 {:else if tool==='pin'}
  <div class="tool-buttons">
   <button class="primary" disabled={busy} onclick={()=>action(async()=>{await api(msgPath()+'/pin','PUT');onClose()})}>Общий закреп</button>
   {#if chat?.kind==='private'}<button class="text-button" disabled={busy} onclick={()=>action(async()=>{await api(msgPath()+'/pin?scope=personal','PUT');onClose()})}>Только для меня</button>{/if}
  </div>
 {:else if tool==='reaction'}
  <div class="reaction-strip">{#each emojis as emoji}<button disabled={busy} onclick={()=>action(async()=>{await api(msgPath()+'/reactions','PUT',{emoji});onClose()})}>{emoji}</button>{/each}</div>
 {:else if tool==='forward'}
  {#each chats.filter(c=>c.kind!=='channel'||c.role!=='member') as item (item.id)}
   <button class="chat-item" disabled={busy} onclick={()=>action(async()=>{
    await api('/chats/'+item.id+'/messages','POST',{client_message_id:crypto.randomUUID(),forward_id:message!.id});onOpen(item);onClose();
   })}><span class="forward-title" title={item.title}>{item.title}</span></button>
  {/each}
 {:else if tool==='receipts'}
  {#each receipts as receipt (receipt.id)}
   <div class="member-row"><span>{receipt.name}</span><small class="row-status">{receipt.read?'Прочитано':receipt.delivered?'Доставлено':'Отправлено'}</small></div>
  {:else}<p class="muted">Получателей нет</p>{/each}
 {:else if tool==='gallery'}
  {#each contents as file,index (index)}<AttachmentView {file}/>{:else}<p class="muted">Вложений пока нет</p>{/each}
 {/if}
 {#if error}<p class="error" role="alert">{error}</p>{/if}
 {#if info}<p class="muted" role="status">{info}</p>{/if}
</dialog>
