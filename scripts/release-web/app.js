const $ = id => document.getElementById(id);
window.addEventListener('hashchange',()=>{if(new URLSearchParams(location.hash.slice(1)).get('token'))location.reload();});
const phases = [['preflight','环境与发布预检'],['prepare','准备版本'],['validate','构建检查与回归'],['build','构建四个组件'],['images','推送并核验镜像'],['metadata','同步发布清单'],['github','推送代码与标签'],['release','创建 Release'],['index','签名并发布索引'],['verify','核验发布结果']];
let token = new URLSearchParams(location.hash.slice(1)).get('token');
try { if(token) sessionStorage.setItem('release-token',token); else token=sessionStorage.getItem('release-token'); } catch {}
history.replaceState(null,'',location.pathname);
let busy=false, initialized=false, checked='', submitted='', lastJob='', checkedAt=0, connectionFailed=false;
const signature=()=>[$('version').value.trim(),$('minimum').value.trim(),$('key').value.trim()].join('\n');
function buttons(){ $('check').disabled=busy||!token; $('publish').disabled=busy||!token||checked!==signature()||!checked||Date.now()-checkedAt>600000||!$('confirm').checked; }
function error(message){$('error').textContent=message; $('error').hidden=!message;}
async function api(path,body){const response=await fetch(path,{cache:'no-store',headers:{'Authorization':'Bearer '+(token||''),...(body?{'Content-Type':'application/json'}:{})},...(body?{method:'POST',body:JSON.stringify(body)}:{})}); const value=await response.json(); if(!response.ok)throw Error(value.error||'请求失败');return value;}
function render(data){
 $('current').textContent=data.currentVersion;
 if(!initialized){initialized=true;const m=/^beta(\d+)\.(\d+)$/.exec(data.currentVersion);$('minimum').value=data.currentVersion;if(m)$('version').value=`beta${m[1]}.${Number(m[2])+1}`;}
 const job=data.job;busy=job?.status==='running';
 if(job){$('status').textContent=({running:'执行中',succeeded:'已完成',failed:'失败'})[job.status];$('summary').textContent=`${job.mode==='check'?'发布预检':'发布任务'} · ${job.version} · ${new Date(job.started*1000).toLocaleString()}`;
 if(job.id!==lastJob||job.status!=='running'){if(job.mode==='check'&&job.status==='succeeded'&&submitted){checked=submitted;checkedAt=Date.now();submitted='';$('hint').textContent='预检通过。确认影响后可开始发布；执行时会再次核对环境。';} else if(job.status==='failed'){$('hint').textContent='任务失败，请查看输出。修复原因后重新预检，再继续发布。';checked='';}lastJob=job.id;}}
 $('steps').replaceChildren(); const active=phases.findIndex(p=>p[0]===job?.stage);
 phases.forEach(([key,label],i)=>{const li=document.createElement('li');li.textContent=`${String(i+1).padStart(2,'0')}  ${label}`;if(job){if((job.mode==='execute'&&job.status==='succeeded')||i<active)li.className='done';if(i===active)li.className=job.status==='failed'?'failed':job.status==='succeeded'?'done':'active';}$('steps').append(li);});
 $('logs').textContent=data.logs.join('\n')||'尚未启动任务。';
 $('history').replaceChildren();
 for(const item of data.history){const row=document.createElement('tr');for(const text of [item.version,item.minimum||'—',item.error||(item.steps||[]).map(s=>phases.find(p=>p[0]===s)?.[1]||s).join(' → '),new Date(item.updated*1000).toLocaleString()]){const td=document.createElement('td');td.textContent=text;row.append(td);}const cell=document.createElement('td');const button=document.createElement('button');button.textContent='填入参数';button.className='subtle';button.disabled=busy;button.onclick=()=>{$('version').value=item.version;$('minimum').value=item.minimum||'';checked='';$('confirm').checked=false;buttons();$('version').focus();};cell.append(button);row.append(cell);$('history').append(row);}
 if(!data.history.length){const row=document.createElement('tr'),cell=document.createElement('td');cell.colSpan=5;cell.textContent='暂无本机发布记录。';row.append(cell);$('history').append(row);}buttons();
}
async function refresh(){try{render(await api('/api/status'));if(connectionFailed)error('');connectionFailed=false;}catch(e){connectionFailed=true;error(e.message);busy=false;checked='';buttons();}}
async function start(mode){if(!$('form').reportValidity())return;busy=true;error('');buttons();try{if(mode==='check')submitted=signature();await api('/api/jobs',{mode,version:$('version').value.trim(),minimum:$('minimum').value.trim(),keyPath:$('key').value.trim(),confirmed:$('confirm').checked});checked='';await refresh();}catch(e){busy=false;submitted='';error(e.message);buttons();}}
document.querySelectorAll('input').forEach(input=>input.addEventListener('input',()=>{if(input.id!=='confirm'){checked='';$('hint').textContent='参数已变化，请重新运行预检。';}buttons();}));
$('form').addEventListener('submit',event=>{event.preventDefault();start('check');});$('publish').onclick=()=>start('execute');$('refresh').onclick=refresh;
if(!token){error('请运行 npm run release:web，并使用启动时自动打开的页面或专用链接。');buttons();}else{refresh();setInterval(refresh,2000);}
