import {graphicsQualities, graphicsSize, type GraphicsQuality} from './graphics-quality';
import {watchRDPSize, type DesktopSize} from './rdp-viewport';
import {canReopenRDP, rdpRetryDelay, type RDPDisposition} from './rdp-recovery';
import {isApiError} from '@/api/core/api-error';
import useAccessMFA from './useAccessMFA';
import {coalesceMouse} from './graphics-mouse';
import SessionWatermark from '@/pages/access/SessionWatermark';
import type {SessionWatermark as WatermarkConfig} from '@/api/session-api';
import {useEffect,useRef,useState} from 'react';
import Guacamole from '@puppeteer/guacamole-common-js';
import requests from '@/api/core/requests';
import BackendRDPToolbox from './BackendRDPToolbox';
import type {TerminalAsset} from './BackendTerminalWorkspace';

const encode=(parts:unknown[])=>parts.map(p=>{const s=String(p);return `${Array.from(s).length}.${s}`}).join(',')+';';
const b64=(s:string)=>btoa(Array.from(new TextEncoder().encode(s),c=>String.fromCharCode(c)).join(''));
type ConnectionMode = 'manual' | 'resize' | 'recovery';
type CloseMode = 'manual' | 'resize' | 'ended';
const transientRequest = (e:unknown) => isApiError(e) && (e.kind==='network'||[502,503,504].includes(e.status));
const terminate = (id:string) => requests.post<void>(`/sessions/${id}/terminate`,undefined,{errorMode:'local'});
export default function BackendGraphicsSession({assetId,asset,connectRequest,onStatus}:{assetId:string;asset?:TerminalAsset;connectRequest:number;onStatus:(id:string,state:string)=>void}){
 const accessMFA=useAccessMFA();
 const [quality,setQuality]=useState<GraphicsQuality>('balanced');
 const [activeQuality,setActiveQuality]=useState<GraphicsQuality>('balanced');
 const [stages,setStages]=useState<{stage:string;label:string;status:string;elapsedMs:number}[]>([]);
 const [watermark,setWatermark]=useState<WatermarkConfig>();
 const container=useRef<HTMLDivElement>(null),generation=useRef(0);
 const close=useRef<(mode:CloseMode)=>Promise<void>>(async()=>{});
 const starts=useRef(Promise.resolve());
 const auditCheck=useRef<AbortController|null>(null);
 const retryTimer=useRef<ReturnType<typeof setTimeout>|undefined>(undefined);
 const retries=useRef(0),lastVisible=useRef<DesktopSize|undefined>(undefined);
 const onViewportChange=useRef<()=>void>(()=>{});
 const clipboardSend=useRef<(text:string)=>boolean>(()=>false),keySend=useRef<(keys:number[])=>void>(()=>{});
 const [sessionId,setSessionId]=useState('');
 const [clipboardError,setClipboardError]=useState({text:'',sequence:0});
 const [remoteClipboard,setRemoteClipboard]=useState({text:'',sequence:0});
 const [state,setState]=useState('尚未连接'),[error,setError]=useState(''),[readonly]=useState(false),[busy,setBusy]=useState(false);
 useEffect(()=>onStatus(assetId,state),[assetId,state,onStatus]);
 const cancelPending=()=>{clearTimeout(retryTimer.current);auditCheck.current?.abort()};
 useEffect(()=>()=>{generation.current++;cancelPending();void close.current('manual').catch(()=>{})},[]);
 useEffect(()=>{
  const viewport=container.current;
  if(!viewport)return;
  const changed=()=>{
   const width=viewport.clientWidth,height=viewport.clientHeight;
   if(document.visibilityState!=='hidden'&&graphicsSize('sharp',width,height))lastVisible.current={width,height};
   onViewportChange.current();
  };
  const observer=new ResizeObserver(changed);
  observer.observe(viewport);document.addEventListener('visibilitychange',changed);changed();
  return ()=>{observer.disconnect();document.removeEventListener('visibilitychange',changed)};
 },[]);
 const connect=(mode:ConnectionMode='manual',selected:GraphicsQuality=quality,previousId?:string)=>{
  const attempt=++generation.current;
  const current=()=>attempt===generation.current;
  cancelPending();
  if(mode==='manual'){retries.current=0;setStages([])}
  setBusy(true);setError('');setActiveQuality(selected);
  setState(mode==='resize'?'正在调整远端分辨率':mode==='recovery'?'正在重新连接':'连接中');
  const recover=async(id:string,reason:'resize'|'recovery')=>{
   const controller=new AbortController();auditCheck.current=controller;
   const checking=reason==='resize'?'正在调整远端分辨率':'连接中断，正在检查会话';
   setBusy(false);setState(checking);
   try{
    const allowed=await canReopenRDP(async()=>{
     setState(checking);
     try{return (await requests.get<{rdpReconnect:RDPDisposition}>(`/sessions/${id}`,{errorMode:'local'})).rdpReconnect}
     catch(e){if(transientRequest(e))return 'wait';throw e}
    },controller.signal,{network:window,onOffline:()=>setState('网络已断开，等待恢复')});
    if(!current())return;
    if(!allowed){setState('已断开');return}
    if(reason==='resize'){connect('resize',selected,id);return}
    const delay=rdpRetryDelay(retries.current);
    if(delay===undefined){setState('自动重连已停止');setError('多次连接未能恢复，请点击“重连”再试。');return}
    setState(`连接中断，${delay/1000} 秒后自动重连（第 ${retries.current+1} 次）`);
    retryTimer.current=setTimeout(()=>{
     if(!current())return;
     if(!navigator.onLine){void recover(id,'recovery');return}
     retries.current++;
     connect('recovery',selected,id);
    },delay);
   }catch(e){if(current()){setState('已断开');setError((e as Error).message)}}
  };
  const start=async()=>{
   if(!current())return;
  try{
   if(mode==='manual')await close.current('manual');
   if(!current())return;
   await accessMFA.verify(mode==='manual');
 if(attempt!==generation.current)return;
 const reservation=await requests.post<{id:string;ticket:string;watermark:WatermarkConfig}>('/sessions',{assetId,readonly},{errorMode:'local'});
   if(!current()){await terminate(reservation.id).catch(()=>{});return}
   close.current=()=>terminate(reservation.id);
   setSessionId(reservation.id);setWatermark(reservation.watermark);
   const tunnel=new Guacamole.Tunnel(),client=new Guacamole.Client(tunnel),parser=new Guacamole.Parser();
   let socket:WebSocket|undefined,heartbeat:ReturnType<typeof setInterval>|undefined,ready=false,disposed=false,rawTransport=false;
   let firstFrameAt:number|undefined,resizeRequiresInteraction=false;
   const viewport=container.current!;
   const measure=()=>document.visibilityState!=='hidden'?graphicsSize(selected,viewport.clientWidth,viewport.clientHeight):undefined;
   const visible=measure(),last=lastVisible.current;
   const initialSize=visible??(last&&graphicsSize(selected,last.width,last.height));
   const sizes=watchRDPSize(initialSize??graphicsQualities[selected],async size=>{
    if(disposed||!ready||!current()||resizeRequiresInteraction||asset?.protocol!=='rdp')return;
    // Some policies require a fresh interactive MFA for every reservation.
    // Leave the connected desktop usable if a resize would need user input.
    try{await accessMFA.verify(false)}
    catch(e){if(current()&&!disposed&&sizes.matches(size)){resizeRequiresInteraction=!transientRequest(e);setError((e as Error).message)}return}
    if(disposed||!ready||!current()||!sizes.matches(size)||socket?.readyState!==WebSocket.OPEN)return;
    void close.current('resize');
    void recover(reservation.id,'resize');
   });
   let flushMouse=()=>{};
   parser.oninstruction=(opcode:string,params:string[])=>{
    tunnel.oninstruction?.(opcode,params);
    if(opcode==='sync'&&firstFrameAt===undefined){firstFrameAt=Date.now();setBusy(false);setState('已连接');sizes.firstFrame()}
   };
   tunnel.connect=()=>{
    const parameters=new URLSearchParams({graphicsTransport:'raw',graphicsDiagnostics:'1'});
    if(asset?.protocol==='rdp'){
     if(previousId)parameters.set('graphicsPreviousSession',previousId);
     parameters.set('graphicsQuality',selected);
     const size=initialSize;
     if(size){
      parameters.set('graphicsWidth',String(size.width));
      parameters.set('graphicsHeight',String(size.height));
     }
    }
    socket=new WebSocket(`${location.protocol==='https:'?'wss:':'ws:'}//${location.host}/api/sessions/${reservation.id}/ws?${parameters}`);
    socket.onopen=()=>{if(disposed||!current())return;socket?.send('3'+reservation.ticket);reservation.ticket='';heartbeat=setInterval(()=>{if(socket?.readyState===WebSocket.OPEN)socket.send('9'+Date.now())},5000)};
    socket.onmessage=event=>{
     if(disposed||attempt!==generation.current)return;const data=String(event.data);
     if(data[0]==='3'){ready=true;tunnel.setState(Guacamole.Tunnel.State.OPEN);setState('等待桌面')}
     else if(data[0]==='P'){try{const step=JSON.parse(data.slice(1));if(typeof step.stage==='string'&&typeof step.label==='string'&&typeof step.status==='string'&&typeof step.elapsedMs==='number')setStages(prev=>[...prev.filter(p=>p.stage!==step.stage),step])}catch{}}
     else if(data[0]==='G'||data[0]==='7'){
      try{if(data[0]==='G'){rawTransport=true;parser.receive(data.slice(1))}else parser.receive(new TextDecoder().decode(Uint8Array.from(atob(data.slice(1)),c=>c.charCodeAt(0))))}
      catch{setError('图形数据解析失败');setState('连接失败');setBusy(false);void close.current('manual').catch(()=>{})}
     }
     else if(data[0]==='8'){try{const text=new TextDecoder('utf-8',{fatal:true}).decode(Uint8Array.from(atob(data.slice(1)),c=>c.charCodeAt(0)));setRemoteClipboard(v=>({text,sequence:v.sequence+1}))}catch{setError('剪贴板文本格式无效')}}
     else if(data[0]==='6')setClipboardError(v=>({text:data.slice(1),sequence:v.sequence+1}));
     else if(data[0]==='0')setError(data.slice(1));
    };
    socket.onclose=event=>{
     if(disposed||!current())return;
     void close.current('ended');
     setState('已断开');setBusy(false);
     if(event.code===1008)setError(previous=>previous||'服务器已结束本次会话，可在访问记录中查看原因。');
     if(asset?.protocol!=='rdp'||(event.code!==1006&&event.code!==1013))return;
     if(firstFrameAt===undefined&&mode==='manual'){
      if(event.code===1013)setError(previous=>previous||'未能打开远端桌面，请查看连接诊断后点击“重连”。');
      return;
     }
     if(firstFrameAt!==undefined&&Date.now()-firstFrameAt>=30000)retries.current=0;
     void recover(reservation.id,'recovery');
    };
    socket.onerror=()=>{if(!disposed)setError('图形连接失败，请检查访问记录。')};
   };
   tunnel.disconnect=()=>{ready=false;clearInterval(heartbeat);socket?.close(1000);tunnel.setState(Guacamole.Tunnel.State.CLOSED)};
   tunnel.sendMessage=(...parts:unknown[])=>{if(parts[0]==='key')flushMouse();if(ready&&socket?.readyState===WebSocket.OPEN)socket.send(rawTransport?'G'+encode(parts):'7'+b64(encode(parts)))};
   const display=client.getDisplay(),element=display.getElement() as HTMLElement;element.tabIndex=0;element.style.outline='none';
   viewport.replaceChildren(element);
   // Scale the current framebuffer locally. Hidden tabs retain their last visible scale.
   const fit=()=>{const w=viewport.clientWidth,h=viewport.clientHeight,dw=display.getWidth(),dh=display.getHeight();if(!disposed&&w>0&&h>0&&dw>0&&dh>0)display.scale(Math.min(w/dw,h/dh))};
   onViewportChange.current=()=>{fit();if(asset?.protocol==='rdp')sizes.observe(measure())};
   display.onresize=fit;onViewportChange.current();
   const keyboard=new Guacamole.Keyboard(element),mouse=new Guacamole.Mouse(element);
   keyboard.onkeydown=(keysym:number)=>{if(!readonly&&ready)client.sendKeyEvent(1,keysym);return false};
   keyboard.onkeyup=(keysym:number)=>{if(!readonly&&ready)client.sendKeyEvent(0,keysym)};
   const sendMouse=(s:Guacamole.Mouse.State)=>{
    if(readonly||!ready)return;
    const scale=display.getScale(),width=display.getWidth(),height=display.getHeight();
    if(!Number.isFinite(scale)||scale<=0||width<1||height<1||!Number.isFinite(s.x)||!Number.isFinite(s.y))return;
    // Fractional layout offsets and dragging outside the display can yield -1.
    // Clamp in remote pixels, preserving button releases at the display edge.
    client.sendMouseState({...s,x:Math.max(0,Math.min(width-1,8192,Math.floor(s.x/scale))),y:Math.max(0,Math.min(height-1,8192,Math.floor(s.y/scale)))},false);
   };
   const moves=coalesceMouse<Guacamole.Mouse.State>(s=>{if(!disposed)sendMouse(s)});
   flushMouse=moves.flush;
   mouse.onmousemove=(s:Guacamole.Mouse.State)=>moves.move({...s});
   mouse.onmousedown=mouse.onmouseup=(s:Guacamole.Mouse.State)=>{flushMouse();sendMouse(s)};
   const focus=()=>element.focus();const blur=()=>{flushMouse();keyboard.reset()};element.addEventListener('mousedown',focus);element.addEventListener('blur',blur);
   client.onerror=()=>{if(!disposed)setError('远程桌面连接已中断，请查看访问记录。')};
   close.current=async how=>{
    if(disposed)return;
    disposed=true;ready=false;clearInterval(heartbeat);sizes.dispose();onViewportChange.current=()=>{};moves.clear();
    clipboardSend.current=()=>false;keySend.current=()=>{};setRemoteClipboard(v=>({text:'',sequence:v.sequence+1}));
    display.onresize=null;keyboard.reset();keyboard.onkeydown=keyboard.onkeyup=null;
    mouse.onmousedown=mouse.onmouseup=mouse.onmousemove=null;element.removeEventListener('mousedown',focus);element.removeEventListener('blur',blur);
    if(socket?.readyState===WebSocket.OPEN)socket.close(how==='resize'?4001:1000,how==='resize'?'resize':'');
    client.disconnect();tunnel.disconnect();element.remove();setSessionId('');
    if(how==='manual')await terminate(reservation.id);
   };
   clipboardSend.current=text=>{if(!ready||readonly||socket?.readyState!==WebSocket.OPEN||new TextEncoder().encode(text).length>16384)return false;try{socket.send('8'+b64(text));return true}catch{return false}};
   keySend.current=keys=>{if(!ready||readonly)return;try{for(const key of keys)client.sendKeyEvent(1,key)}finally{for(const key of [...keys].reverse())client.sendKeyEvent(0,key)}};
   client.connect();
  }catch(e){
   if(current()){
    await close.current('manual').catch(()=>{});
    if(!current())return;
    setError((e as Error).message);setState('连接失败');setBusy(false);
    if(previousId&&transientRequest(e))void recover(previousId,'recovery');
   }
  }
  };
  starts.current=starts.current.then(start,start);
 };
    useEffect(()=>{if(busy||state==='已连接')return;const timer=setTimeout(()=>void connect(),0);return ()=>clearTimeout(timer)},[connectRequest]);
 return <div style={{height:'100%',minHeight:0,minWidth:0,display:'flex',flexDirection:'column',background:'#1e1e1e',color:'#ddd'}}>
 {accessMFA.dialog}

  {asset?.protocol==='rdp'&&<div style={{padding:'6px 12px',display:'flex',alignItems:'center',gap:8,flexWrap:'wrap'}}>
   <label>画质 <select aria-label="远程桌面画质" value={quality} disabled={busy} onChange={e=>setQuality(e.target.value as GraphicsQuality)} style={{color:'#222'}}>{Object.entries(graphicsQualities).map(([key,q])=><option key={key} value={key}>{q.label}</option>)}</select></label>
   <span>{graphicsQualities[quality].detail}。调整窗口后会自动重连以匹配远端分辨率。</span>
   <button disabled={busy} onClick={()=>void connect()} style={{color:'#222'}}>重连{quality!==activeQuality?'应用画质':''}</button>
  </div>}
  <details style={{padding:'4px 12px'}}><summary aria-live="polite">{state} · 连接诊断</summary>{stages.map(s=><div key={s.stage}>{s.label}：{s.status==='running'?'进行中':s.status==='timeout'?'超时':s.status==='failed'?'失败':'完成'}{s.status!=='running'&&`（${s.elapsedMs} ms）`}</div>)}<div>协议协商完成后仍需等待远端认证和首帧；失败请结合访问记录与图形服务日志检查。</div></details>
  {error&&<div role="alert" style={{padding:12,color:'#ff9b9b'}}>{error}</div>}
  <div aria-label="远程桌面" style={{position:'relative',isolation:'isolate',flex:1,overflow:'hidden',minHeight:0,minWidth:0}}><div ref={container} style={{position:'absolute',inset:0,overflow:'hidden'}}/><SessionWatermark watermark={watermark} zIndex={2}/>{asset?.protocol==='rdp'&&<BackendRDPToolbox sessionId={sessionId} connected={state==='已连接'} readonly={readonly} remoteClipboard={remoteClipboard} clipboardError={clipboardError} onPaste={text=>clipboardSend.current(text)} onKeys={keys=>keySend.current(keys)}/>}</div>
 </div>;
}
