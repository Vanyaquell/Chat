<script lang="ts">
 import {fileBlob,type Attachment} from './api';
 import {color,initials} from './ui';
 let {id,title,avatar,small=false}:{id:number;title:string;avatar?:number|null;small?:boolean}=$props();
 let src=$state('');
 $effect(()=>{
  const fid=avatar;src='';
  if(!fid)return;
  const controller=new AbortController();
  let url='';
  fileBlob({id:fid} as Attachment,controller.signal).then(blob=>{
   if(controller.signal.aborted)return;
   url=URL.createObjectURL(blob);src=url;
  }).catch(()=>{});
  return ()=>{controller.abort();if(url)URL.revokeObjectURL(url)};
 });
</script>
<span class={'avatar '+color(id)+(small?' small':'')} aria-hidden="true">
 {#if src}<img alt="" {src}/>{:else}{initials(title)}{/if}
</span>
<style>img{width:100%;height:100%;object-fit:cover;border-radius:inherit}</style>
