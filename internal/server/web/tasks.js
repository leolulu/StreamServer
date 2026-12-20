'use strict'
const $=id=>document.getElementById(id)
const encoderName=id=>({amf:'AMD AMF',nvenc:'NVIDIA NVENC',qsv:'Intel QSV',software:'软件编码'})[id]||id
const count=n=>n.toLocaleString('zh-CN')
function node(tag,cls,value){
  const n=document.createElement(tag)
  n.className=cls
  if(value!=null)n.textContent=value
  return n
}
function size(n){
  const k=n?Math.min(Math.floor(Math.log(n)/Math.log(1024)),4):0
  return (n/1024**k).toFixed(k>1?2:0)+' '+['B','KiB','MiB','GiB','TiB'][k]
}
function bitrate(value){
  if(!value)return '—'
  return value>=1000000?Number((value/1000000).toFixed(2))+' Mbps':Math.round(value/1000)+' kbps'
}
function position(sec){
  return [Math.floor(sec/3600),Math.floor(sec/60)%60,Math.floor(sec)%60].map(x=>String(x).padStart(2,'0')).join(':')
}
function speed(t){return t.speed?Number(t.speed.toFixed(2))+'×':'—'}
function duration(ms){return ms<1000?Math.round(ms)+' ms':(ms/1000).toFixed(2)+' 秒'}
function pipeline(t){
  const decode=t.decoder==='d3d11va'?'D3D11 硬解':t.decoder==='software'?'软解':''
  return [decode,encoderName(t.encoder)].filter(Boolean).join(' → ')+(t.fallback?' · 回退':'')
}
function performanceLine(t,live){
  const parts=[]
  if(t.first_ms)parts.push('首段 '+duration(t.first_ms))
  else if(live&&t.encoder)parts.push('已用 '+duration(t.age*1000))
  if(t.queue_ms>=100)parts.push('排队 '+duration(t.queue_ms))
  if(t.usage){
    parts.push('CPU '+t.usage.cpu_percent.toFixed(1)+'%')
    const bytes=live?t.usage.memory_bytes:t.usage.peak_bytes
    if(bytes)parts.push((live?'内存 ':'峰值 ')+size(bytes))
  }
  return parts.join(' · ')
}
function file(t){
  const n=node('strong','filename',t.file)
  n.title=t.file
  return n
}
function resolution(t){return t.width?t.width+'×'+t.height:t.height?t.height+'p':'原始尺寸'}
function profile(t){
  const parts=[resolution(t),bitrate(t.bitrate),Number(t.fps.toFixed(2))+' fps']
  parts.push(t.audio_track?'音轨 '+t.audio_track+' · '+bitrate(t.audio_bitrate):'无音频')
  if(t.subtitle)parts.push('字幕 '+t.subtitle)
  if(t.external_subtitle)parts.push('外挂 '+t.external_subtitle)
  if(t.hdr)parts.push('HDR ('+t.hdr+') → SDR')
  return parts.join('  ·  ')
}
function badge(t){
  const state={queued:'排队中',encoding:'转码中',cached:'缓存命中',produced:'已生成',failed:'失败'}
  return node('span','pill '+t.state,state[t.state])
}
function liveRow(t){
  const row=node('article','job')
  const main=node('div','job-main'),head=node('div','job-heading')
  head.append(badge(t),file(t))
  main.append(head,node('p','profile',profile(t)))
  const perf=performanceLine(t,true)
  if(perf)main.append(node('p','performance',perf))
  const sub=node('div','job-sub')
  const label=t.encoder?pipeline(t):'等待空闲转码器'
  sub.append(node('strong','',label),node('span','',t.encoder?(t.speed?speed(t)+' 实时速度':'生成首段'):'等待 '+Math.floor(t.age)+' 秒'))
  const time=node('div','job-time')
  time.append(node('strong','',position(t.position)),node('span','', '总时长 '+position(t.duration)))
  row.append(main,time,sub)
  return row
}
function recentRow(t){
  const row=node('div','history')
  const label=node('div','result-file')
  const details=[position(t.position),resolution(t),bitrate(t.bitrate)]
  if(t.encoder)details.push(pipeline(t))
  if(t.hdr)details.push(t.hdr+' → SDR')
  label.append(file(t),node('span','',details.join(' · ')))
  const extra=t.problem||performanceLine(t,false)
  if(extra)label.append(node('p',t.problem?'problem':'performance',extra))
  label.title=profile(t)
  row.append(label,badge(t))
  for(const [title,value,cls] of [['分段',t.bytes?size(t.bytes):'—','packet'],['码率',bitrate(t.ts_bitrate),'total-rate'],['速度',speed(t),'speed']]){
    const cell=node('span',cls)
    cell.append(node('i','mobile-label',title+' '),document.createTextNode(value))
    row.append(cell)
  }
  row.append(node('span','age',t.age<1?'刚刚':Math.floor(t.age)+' 秒前'))
  return row
}
function render(d){
  $('encoder').textContent=encoderName(d.encoder)
  $('active').textContent=count(d.active_workers)
  $('capacity').textContent='/ '+d.worker_limit
  $('waiting').textContent='排队 '+count(d.queued)+' 个'
  $('created').textContent=count(d.segments_created)
  $('failures').textContent='转码失败 '+count(d.failures)+' 次'
  $('failures').classList.toggle('errors',!!d.failures)
  $('hits').textContent=count(d.cache_hits)
  $('joined').textContent='合并请求 '+count(d.shared_requests)+' 次'
  const [number,unit]=size(d.cache_bytes).split(' ')
  $('used').textContent=number
  $('unit').textContent=unit
  $('cache').textContent='上限 '+size(d.cache_limit)
  $('configIssue').hidden=!d.config_error
  $('issue').hidden=!d.last_failure
  $('issue').textContent=d.last_failure?'最近一次失败 · '+d.last_failure:''
  $('sent').textContent=size(d.sent_bytes)
  $('outgoing').textContent=d.send_bps?bitrate(d.send_bps):'0 kbps'
  const running=d.live.filter(t=>t.usage)
  const sum=key=>running.reduce((total,t)=>total+t.usage[key],0)
  $('cpu').textContent=running.length?sum('cpu_percent').toFixed(1)+'%':'—'
  $('memory').textContent=sum('memory_bytes')?size(sum('memory_bytes')):'—'
  $('liveCount').textContent=(d.live.length-d.queued)+' 个运行中 · '+d.queued+' 个排队'
  $('live').replaceChildren(...d.live.map(liveRow))
  $('idle').hidden=!!d.live.length
  $('columns').hidden=!d.recent.length
  $('recent').replaceChildren(...d.recent.map(recentRow))
  $('quiet').hidden=!!d.recent.length
}
let timer,request
async function refresh(){
  clearTimeout(timer)
  if(document.hidden||request)return
  const ctrl=new AbortController()
  request=ctrl
  const timeout=setTimeout(()=>ctrl.abort(),5000)
  let ok=false
  try{
    const r=await fetch('./_ui/tasks',{headers:{'X-StreamServer-UI':'1'},signal:ctrl.signal,cache:'no-store'})
    if(!r.ok)throw Error()
    const data=await r.json()
    if(ctrl.signal.aborted)return
    render(data)
    ok=true
  }catch{
    // A subsequent successful poll restores the page without a reload.
  }finally{
    clearTimeout(timeout)
    request=null
    $('report').hidden=!ok
    $('disconnected').hidden=ok
    $('dot').className=ok?'ok':'fail'
    $('state').textContent=ok?'服务在线':'连接中断'
    $('updated').textContent=ok?new Date().toLocaleTimeString('zh-CN',{hour12:false})+' 更新':'等待重连'
    if(!ok)$('encoder').textContent=''
    if(!document.hidden)timer=setTimeout(refresh,ok?1000:3000)
  }
}
$('refresh').onclick=refresh
document.addEventListener('visibilitychange',()=>{
  if(document.hidden){
    clearTimeout(timer)
    request?.abort()
  }else refresh()
})
refresh()
