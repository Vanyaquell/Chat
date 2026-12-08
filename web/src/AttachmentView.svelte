<script lang="ts">
 import {Download,FileText} from 'lucide-svelte';
 import {fileBlob,mediaURL,saveAttachment,explain,type Attachment} from './api';
 import {size} from './ui';
 let {file,onImage}: {file:Attachment; onImage?: (src:string)=>void}=$props();
 let src=$state(''), opened=$state(false), error=$state('');
 let image=$derived(file.mime.startsWith('image/'));
 let media=$derived(/^(audio|video)\//.test(file.mime));
 $effect(()=>{
  const item=file;
  src='';
  if (!image && !(media && opened)) return;
  const direct=media && mediaURL(item);
  if(direct){src=direct;return}
  let local='';
  const control=new AbortController();
  fileBlob(item,control.signal).then(blob=>{
   if(control.signal.aborted)return;
   local=URL.createObjectURL(blob);src=local;
  }).catch(reason=>{if(!control.signal.aborted)error=explain(reason)});
  return ()=>{control.abort();if(local)URL.revokeObjectURL(local)};
 });
</script>
{#if image && src}
 <button class="inline-image" aria-label={'Открыть '+file.name} onclick={()=>onImage?.(src)}><img src={src} alt={file.name} loading="lazy" /></button>
{/if}
{#if media && !opened}<button class="text-button" onclick={()=>opened=true}>Воспроизвести</button>{/if}
{#if media && src}
 {#if file.mime.startsWith('video/')}<video controls {src} preload="metadata" playsinline><track kind="captions" /></video>
 {:else}<audio controls {src} preload="metadata"></audio>{/if}
{/if}
<button class="file-card" title={file.name} onclick={()=>saveAttachment(file).catch(reason=>error=explain(reason))}>
 <FileText size={19}/><span><strong>{file.name}</strong><small>{size(file.size)}</small></span><Download size={17}/>
</button>
{#if error}<small class="error">{error}</small>{/if}
<style>
 video,audio {max-width:100%;width:320px;display:block;margin:4px 0}
</style>
