import { Capacitor } from '@capacitor/core';
import { PushNotifications } from '@capacitor/push-notifications';
import {api} from './api';

const android=Capacitor.getPlatform()==='android';
type Config={web_public_key:string;android:boolean};

export async function connectPush(open:(id:number)=>void){
  if(!android)return;
  const config=await api<Config>('/push/config');
  if(!config.android)return;
  const token=await PushNotifications.addListener('registration',entry=>{
    void api('/push/subscription','PUT',{kind:'fcm',endpoint:entry.value}).catch(()=>{});
  });
  const click=await PushNotifications.addListener('pushNotificationActionPerformed',event=>{
    const id=Number(event.notification.data?.chatId);
    if(Number.isSafeInteger(id) && id>0)open(id);
  });
  if((await PushNotifications.checkPermissions()).receive==='granted')void PushNotifications.register().catch(()=>{});
  return ()=>{void token.remove();void click.remove()};
}

export async function enablePush(){
  const config=await api<Config>('/push/config');
  if(android){
    if(!config.android)throw new Error('Сервер FCM не настроен');
    if((await PushNotifications.requestPermissions()).receive!=='granted')throw new Error('Уведомления выключены');
    await PushNotifications.register();
    return 'Уведомления Android разрешены';
  }
  if(!('Notification' in window) || !('serviceWorker' in navigator))throw new Error('Уведомления недоступны');
  if(await Notification.requestPermission()!=='granted')throw new Error('Уведомления выключены');
  if(!config.web_public_key)return 'Уведомления разрешены для открытого приложения';
  const registration=await navigator.serviceWorker.ready;
  const key=config.web_public_key.replace(/-/g,'+').replace(/_/g,'/');
  const raw=Uint8Array.from(atob(key.padEnd(Math.ceil(key.length/4)*4,'=')),char=>char.charCodeAt(0));
  const existing=await registration.pushManager.getSubscription();
  const subscription=existing??await registration.pushManager.subscribe({userVisibleOnly:true,applicationServerKey:raw});
  const data=subscription.toJSON();
  await api('/push/subscription','PUT',{kind:'web',endpoint:data.endpoint,auth:data.keys?.auth,p256dh:data.keys?.p256dh});
  return 'Web Push включён';
}
