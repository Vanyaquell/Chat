import { mount } from 'svelte';
import App from './App.svelte';
import './style.css';
import {native} from './api';
if (!native && import.meta.env.PROD && 'serviceWorker' in navigator) {
  void navigator.serviceWorker.register('./sw.js').catch(() => {});
}

mount(App, { target: document.getElementById('app')! });
