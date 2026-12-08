import type { Chat, Message, User } from './api';

const key='chat-offline-history-v1';
type Cache = {user:User;chats:Chat[]; history:Record<number,Message[]>;until:number};

export function offlineCache(): Cache | undefined {
  try {
    const data=JSON.parse(localStorage.getItem(key)??'null') as Cache|null;
    if(data && data.until>Date.now())return data;
    localStorage.removeItem(key);
  }catch{}
}
export function cacheAccount(user:User,chats:Chat[]){
  const previous=offlineCache();
  const cutoffs=new Map(chats.map(chat=>[String(chat.id),chat.history_cleared_seq??0]));
  const history=previous?.user.id===user.id?Object.fromEntries(
    Object.entries(previous.history).flatMap(([id,items])=>{
      const cutoff=cutoffs.get(id);
      return cutoff===undefined?[]:[[id,items.filter(item=>item.seq>cutoff)]];
    })
  ):{};
  save({user,chats,history,until:Date.now()+86400000});
}
export function cacheHistory(id:number,messages:Message[]){
  const stored=offlineCache();if(!stored || !stored.chats.some(chat=>chat.id===id))return;
  delete stored.history[id];
  const recent=Object.entries(stored.history).slice(-5);
  stored.history={...Object.fromEntries(recent),[id]:messages.slice(-80)};
  save(stored);
}
export function clearOffline(){try{localStorage.removeItem(key)}catch{}}
function save(data:Cache){
  try{localStorage.setItem(key,JSON.stringify(data))}catch{
    try{localStorage.setItem(key,JSON.stringify({...data,history:{}}))}catch{}
  }
}
