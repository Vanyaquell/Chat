<script lang="ts">
 import {tick} from 'svelte';
 import {Check,CheckCheck,MoreHorizontal,Pencil,Reply,Trash2} from 'lucide-svelte';
 import {type Message} from './api';
 import {color, initials, inviteToken, time} from './ui';
 import AttachmentView from './AttachmentView.svelte';
 export type Reaction={message_id:number;emoji:string;count:number;mine:boolean};
 let {message,mine,read,delivered=false,group,comments=false,reactions=[],onReply,onEdit,onDelete,onQuote,onImage,onAction,onInvite}:{
  message:Message; mine:boolean; read:boolean; delivered?:boolean; group:boolean; comments?:boolean; reactions?:Reaction[];
  onReply:()=>void;onEdit:()=>void;onDelete:()=>void;onQuote:(id:number)=>void;onImage:(src:string)=>void;
  onAction:(action:string,emoji?:string,mine?:boolean)=>void;onInvite:(token:string)=>void;
 }=$props();
 let open=$state(false), placement=$state<{left:number;top:number}>();
 let trigger=$state<HTMLButtonElement>(), menu=$state<HTMLDivElement>();
 function placeMenu(){
  if(!open || !trigger || !menu)return;
  const anchor=trigger.getBoundingClientRect();
  const {width,height}=menu.getBoundingClientRect();
  const left=Math.max(8,Math.min(mine?anchor.right-width:anchor.left,window.innerWidth-width-8));
  const top=Math.max(8,Math.min(anchor.bottom+4+height<=window.innerHeight-8?anchor.bottom+4:anchor.top-height-4,window.innerHeight-height-8));
  placement={left,top};
 }
 async function toggleMenu(){
  if(open){open=false;return}
  placement=undefined;
  open=true;
  await tick();
  placeMenu();
 }
 $effect(()=>{
  if(!open)return;
  const dismiss=(event:Event)=>{if(!menu?.contains(event.target as Node) && !trigger?.contains(event.target as Node))open=false};
  const escape=(event:KeyboardEvent)=>{if(event.key==='Escape'){open=false;trigger?.focus()}};
  const resize=()=>open=false;
  document.addEventListener('pointerdown',dismiss);
  window.addEventListener('scroll',placeMenu,true);
  window.addEventListener('keydown',escape);
  window.addEventListener('resize',resize);
  return ()=>{
   document.removeEventListener('pointerdown',dismiss);
   window.removeEventListener('scroll',placeMenu,true);
   window.removeEventListener('keydown',escape);
   window.removeEventListener('resize',resize);
  };
 });
 let files=$derived(message.files?.length?message.files:message.file?[message.file]:[]);
 function act(action:string){open=false;onAction(action)}
 const inviteLink = /https?:\/\/[\w.:[\]-]+\/#invite=[\w-]{43}(?![\w\-/=&?#])/i;
 const markup = /\*\*[^*\n]+\*\*|`[^`\n]+`|_[^_\n]+_/;
 const links = new RegExp('('+inviteLink.source+')','gi');
 const formatted = new RegExp('('+inviteLink.source+'|'+markup.source+')','gi');
 const parts=$derived(message.text.split(formatted));
</script>
{#snippet inviteAnchor(text: string)}
 {@const token = inviteToken(text)}
 {#if token}<a class="invite-link" href={'/#invite='+token} onclick={event=>{event.preventDefault();onInvite(token)}}>{text}</a>{:else}{text}{/if}
{/snippet}
{#snippet linked(text: string)}
 {#each text.split(links) as part, index}
  {#if index%2===1}{@render inviteAnchor(part)}{:else}{part}{/if}
 {/each}
{/snippet}
<div class:mine class="message-row" data-seq={message.seq} id={'message-'+message.id}>
 {#if !mine}<span class={'avatar small '+color(message.sender_id)} aria-hidden="true">{initials(message.author)}</span>{/if}
 <div class="message-card">
  {#if group && !mine}<div class="message-author">{message.author}</div>{/if}
  {#if message.deleted_at}<p class="deleted">Сообщение удалено</p>{:else}
   {#if message.forwarded_author}<div class="message-author">Переслано от {message.forwarded_author}</div>{/if}
   {#if message.reply}<button class="quote" onclick={()=>onQuote(message.reply!.id)}>
    <strong>{message.reply.deleted?'Ответ':message.reply.author}</strong><span>{message.reply.deleted?'Сообщение удалено':message.reply.text}</span>
   </button>{/if}
   {#each files as file (file.id)}<AttachmentView {file} {onImage}/>{/each}
   {#if message.text}<p>{#each parts as part, index}
    {#if index%2===0}{part}
    {:else if part.startsWith('**')}<strong>{@render linked(part.slice(2,-2))}</strong>
    {:else if part.startsWith('_')}<em>{@render linked(part.slice(1,-1))}</em>
    {:else if part.startsWith('`')}<code>{part.slice(1,-1)}</code>
    {:else}{@render inviteAnchor(part)}
    {/if}
   {/each}</p>{/if}
   {#if reactions.length}<div class="reaction-strip">{#each reactions as reaction (reaction.emoji)}
    <button class:selected={reaction.mine} aria-pressed={reaction.mine} onclick={()=>onAction('toggleReaction',reaction.emoji,reaction.mine)}>{reaction.emoji} {reaction.count}</button>
   {/each}</div>{/if}
  {/if}
  <div class="message-meta">
   {#if message.edited_at && !message.deleted_at}<span>изменено</span>{/if}
   <time datetime={message.created_at}>{time(message.created_at)}</time>
   {#if mine && !message.deleted_at}
    {#if group}<button class="text-button" onclick={()=>act('receipts')}>Доставка</button>
    {:else}<span class:read title={read?'Прочитано':delivered?'Доставлено':'Отправлено'} aria-label={read?'Прочитано':delivered?'Доставлено':'Отправлено'}>
     {#if read || delivered}<CheckCheck size={15}/>{:else}<Check size={15}/>{/if}
    </span>{/if}
   {/if}
  </div>
 </div>
 {#if !message.deleted_at}
  <div class="message-menu">
   <button class="icon message-options" aria-label="Действия с сообщением" aria-expanded={open} bind:this={trigger} onclick={toggleMenu}><MoreHorizontal size={17}/></button>
   {#if open}
    <div class="menu" bind:this={menu} class:positioned={placement} style:--menu-left={placement ? placement.left+'px' : '0px'} style:--menu-top={placement ? placement.top+'px' : '0px'}>
     <button onclick={()=>{open=false;onReply()}}><Reply size={15}/> Ответить</button>
     <button onclick={()=>act('reaction')}>Поставить реакцию</button>
     <button onclick={()=>act('forward')}>Переслать</button>
     <button onclick={()=>act('pin')}>Закрепить или открепить</button>
     {#if comments}<button onclick={()=>act('comments')}>Комментарии</button>{/if}
     {#if mine}
      <button onclick={()=>{open=false;onEdit()}}><Pencil size={15}/> Изменить</button>
      <button class="danger" onclick={()=>{open=false;onDelete()}}><Trash2 size={15}/> Удалить</button>
     {/if}
    </div>
   {/if}
  </div>
 {/if}
</div>
