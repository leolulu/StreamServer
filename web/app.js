'use strict'
const $ = id => document.getElementById(id)
const here = new URL('./', location.href)
let base = here.href
let cwd = '', entries = [], selected = '', info, defaults, pending, nav
let sidecars = [], otherSubtitles = [], subtitleValue = 'none'
const shareLabels = new Map()
let toastTimeout
const choices = {
  resolution: ['分辨率', ['source','2160p','1440p','1080p','720p','540p','480p','360p','240p','1920x1080','1280x720','854x480'], '如 960x540'],
  bitrate: ['视频码率', ['12M','8M','6M','4M','3M','2M','1.5M','1M','800k','600k','400k'], '如 1.2M'],
  fps: ['帧率', ['source','60','50','30','25','24','24000/1001','20','15','12','10'], '如 18'],
  audio_bitrate: ['音频码率', ['320k','256k','192k','160k','128k','96k','64k','48k','32k'], '如 112k']
}
const controls = {}
const languages = {eng:'英语',jpn:'日语',chi:'中文',zho:'中文',cmn:'普通话',yue:'粤语',kor:'韩语',por:'葡萄牙语',spa:'西班牙语',ara:'阿拉伯语',fre:'法语',fra:'法语',ger:'德语',deu:'德语',ita:'意大利语',rus:'俄语',tha:'泰语',hin:'印地语',zh:'中文',en:'英语',ja:'日语'}
function el(tag, cls, text){
  const node=document.createElement(tag)
  if(cls)node.className=cls
  if(text!=null)node.textContent=text
  return node
}
function icon(id){
  const ns='http://www.w3.org/2000/svg'
  const svg=document.createElementNS(ns,'svg')
  svg.setAttribute('aria-hidden','true')
  const use=document.createElementNS(ns,'use')
  use.setAttribute('href','#'+id)
  svg.append(use)
  return svg
}
function button(cls,title,symbol,action){
  const node=el('button',cls)
  node.title=title
  node.setAttribute('aria-label',title)
  if(symbol)node.append(icon(symbol))
  node.onclick=action
  return node
}
function toast(msg){
  $('toast').textContent=msg
  $('toast').hidden=false
  clearTimeout(toastTimeout)
  toastTimeout=setTimeout(()=>$('toast').hidden=true,2200)
}
async function api(which,path,signal){
  const u=new URL('_ui/'+which,here)
  u.searchParams.set('path',path)
  const r=await fetch(u,{signal,headers:{'X-StreamServer-UI':'1'}})
  if(!r.ok){
    const error=Error((await r.text()).trim().slice(0,120)||'请求失败')
    error.status=r.status
    throw error
  }
  return r.json()
}
function size(n){
  if(!n)return '0 B'
  const k=Math.min(Math.floor(Math.log(n)/Math.log(1024)),4)
  return (n/1024**k).toFixed(k>1?2:0)+' '+['B','KB','MB','GB','TB'][k]
}
function duration(s){
  return [Math.floor(s/3600),Math.floor(s%3600/60),Math.floor(s%60)].map(x=>String(x).padStart(2,'0')).join(':')
}
function optionLabel(key,v){
  if(v==='source')return key==='fps'?'跟随原片':'原始尺寸'
  if(key==='fps')return (v==='24000/1001'?'23.976':v)+' fps'
  if(key==='resolution')return v.replace('x',' × ')
  return v.replace(/M$/i,' Mbps').replace(/k$/i,' kbps')
}
function makeChoice(key,[label,values,placeholder]){
  const box=$(key)
  const heading=el('label',null,label)
  const list=el('div','select'), select=el('select')
  select.id=key+'-pick'
  for(const v of values)select.add(new Option(optionLabel(key,v),v))
  select.add(new Option('自定义…','custom'))
  list.append(select,icon('down'))
  const edit=el('div','custom'),field=el('input')
  field.id=key+'-edit'
  field.placeholder=placeholder
  field.spellcheck=false
  field.maxLength=24
  const reset=button('icon','返回预设选项','down',()=>{set(defaults[key]);update();select.focus()})
  edit.append(field,reset)
  box.append(heading,list,edit)
  function toggle(custom){
    list.hidden=custom
    edit.hidden=!custom
    heading.htmlFor=custom?field.id:select.id
  }
  function set(v){
    const custom=!values.includes(v)
    select.value=custom?'custom':v
    field.value=v
    toggle(custom)
  }
  toggle(false)
  select.onchange=()=>{
    if(select.value==='custom'){
      toggle(true)
      field.focus()
      field.select()
    }else field.value=select.value
    update()
  }
  field.oninput=update
  controls[key]={get:()=>list.hidden?field.value.trim():select.value,set,disable:v=>{select.disabled=field.disabled=reset.disabled=v}}
}
function validateRate(value,min,max,what){
  const match=value.match(/^(\d{1,9}(?:\.\d{1,3})?)([kKmM]?)$/)
  const rate=match&&Number(match[1])*({'':1,k:1000,m:1000000}[match[2].toLowerCase()])
  if(!match||rate<min||rate>max)throw Error(what)
}
function parameters(){
  const p=Object.fromEntries(Object.keys(controls).map(k=>[k,controls[k].get()]))
  validateRate(p.bitrate,32000,100000000,'视频码率需在 32k 到 100M 之间，例如 1.5M')
  if($('audio').value!=='none')validateRate(p.audio_bitrate,32000,320000,'音频码率需在 32k 到 320k 之间，例如 96k')
  const f=p.fps.split('/').map(Number)
  if(p.fps!=='source'&&(!/^\d{1,9}(\/\d{1,7})?$/.test(p.fps)||!(f[0]/(f[1]??1)>=1&&f[0]/(f[1]??1)<=120)||f[1]>1000000))throw Error('帧率可填 1–120 的整数或 24000/1001 这样的分数')
  const d=p.resolution.match(/^(?:(\d{1,4})x)?(\d{1,4})(p?)$/)
  if(p.resolution!=='source'&&(!d||+d[2]<64||+d[2]>4320||+d[2]%2||d[1]&&(d[3]||+d[1]<64||+d[1]>7680||+d[1]%2)))throw Error('请填写偶数高度或宽高，例如 540p 或 960x540')
  if($('audio').value==='none')delete p.audio_bitrate
  p.audio=$('audio').value
  if($('subtitle').value!=='none')p.subtitle=$('subtitle').value
  return p
}
function update(){
  const muted=$('audio').value==='none'
  controls.audio_bitrate.disable(muted)
  $('subHint').textContent=$('subtitle').value!=='none'?'实时烧入画面':info&&$('subtitle').disabled?'没有可用字幕':''
  $('warning').hidden=true
  let result=''
  if(selected&&info){
    try{
      const path=selected.split('/').map(encodeURIComponent).join('/')+'.m3u8'
      const u=new URL(path,base)
      u.search=new URLSearchParams(parameters()).toString()
      result=u.href
    }catch(e){
      $('warning').textContent=e.message
      $('warning').hidden=false
    }
  }
  $('url').value=result
  $('copyUrl').disabled=!result
}
function reset(){
  if(!defaults)return
  for(const [k,c] of Object.entries(controls))c.set(defaults[k])
  if(info)trackOptions()
  update()
}
function describe(t,i){
  const lang=languages[t.language]||(t.language==='und'?'':t.language)
  const codec={subrip:'SRT',hdmv_pgs_subtitle:'PGS',dvd_subtitle:'VobSub',dvb_subtitle:'DVB'}[t.codec]||t.codec.toUpperCase()
  const channel=t.channels?({1:'单声道',2:'双声道',6:'5.1',8:'7.1'}[t.channels]||t.channels+' 声道'):''
  return [String(i+1).padStart(2,'0'),lang,t.title,codec,channel,t.default?'默认':'',t.forced?'强制':'',t.render==='unsupported'?'暂不支持':''].filter(Boolean).join(' · ')
}
function trackOptions(){
  const aud=$('audio'),sub=$('subtitle')
  const a=info.audio||[],s=info.subtitles||[]
  aud.replaceChildren()
  a.forEach((t,i)=>aud.add(new Option(describe(t,i),String(i+1))))
  aud.add(new Option(a.length?'关闭声音':'无音轨','none'))
  const pref=defaults.audio
  if(!a.length||pref==='none')aud.value='none'
  else aud.value=Number(pref)>0&&Number(pref)<=a.length?pref:String(Math.max(0,a.findIndex(t=>t.default))+1)
  aud.disabled=!a.length
  sub.replaceChildren(new Option('不添加字幕','none'))
  subtitleValue='none'
  const embedded=el('optgroup'),matched=el('optgroup')
  embedded.label='内嵌字幕'
  matched.label='同名外挂'
  s.forEach((t,i)=>{
    const o=new Option(describe(t,i),String(i+1))
    o.disabled=t.render==='unsupported'
    embedded.append(o)
  })
  if(s.length)sub.append(embedded)
  const stem=name=>name.slice(0,name.lastIndexOf('.')).toLowerCase()
  const video=stem(selected.split('/').pop())
  otherSubtitles=[]
  for(const name of sidecars){
    const base=stem(name)
    if(base===video||base.startsWith(video+'.'))matched.append(new Option(name,'file:'+name))
    else otherSubtitles.push(name)
  }
  if(matched.childElementCount)sub.append(matched)
  if(otherSubtitles.length)sub.add(new Option('从同目录选择…','more'))
  sub.disabled=!s.length&&!sidecars.length
}
function renderSubtitles(){
  const list=$('subtitleList'),filter=$('subtitleQuery').value.trim().toLowerCase()
  const items=document.createDocumentFragment()
  for(const name of otherSubtitles){
    if(!name.toLowerCase().includes(filter))continue
    const item=el('button','',name)
    if(subtitleValue==='file:'+name){
      item.setAttribute('aria-current','true')
      item.append(icon('check'))
    }
    item.onclick=()=>{
      const sub=$('subtitle')
      $('otherSubtitle')?.remove()
      subtitleValue='file:'+name
      const option=new Option('外挂 · '+name,subtitleValue)
      option.id='otherSubtitle'
      sub.lastElementChild.before(option)
      sub.value=subtitleValue
      $('subtitleDialog').close()
      update()
    }
    items.append(item)
  }
  if(!items.childElementCount)items.append(el('p','','没有匹配的字幕文件'))
  list.replaceChildren(items)
  list.scrollTop=0
}
function clearChoice(){
  pending?.abort()
  if($('subtitleDialog').open)$('subtitleDialog').close()
  info=null
  selected=''
  $('name').textContent='请选择视频'
  $('name').title=''
  $('meta').textContent='选择文件后可查看音轨和字幕轨'
  $('subtitle').replaceChildren(new Option('不添加字幕','none'))
  $('audio').replaceChildren(new Option('默认音轨','default'))
  $('audio').disabled=$('subtitle').disabled=true
  update()
}
async function choose(item){
  clearChoice()
  const token=new AbortController()
  pending=token
  selected=cwd+'/'+item.name
  $('name').textContent=$('name').title=item.name
  $('meta').textContent='正在读取媒体信息…'
  highlight()
  try{
    const data=await api('media',selected,token.signal)
    if(token.signal.aborted)return
    info=data
    const details=[duration(info.duration),info.width+' × '+info.height,info.codec.toUpperCase(),Number(info.fps.toFixed(3))+'\u00a0fps']
    if(info.hdr)details.unshift('HDR ('+info.hdr+') → SDR')
    $('meta').textContent=details.join('  ·  ')
    trackOptions()
    update()
    return true
  }catch(e){
    if(!token.signal.aborted)$('meta').textContent=e.message
    return false
  }
}
function highlight(){
  for(const row of $('rows').children){
    if(!row.dataset.file)continue
    const active=selected===cwd+'/'+row.dataset.file
    row.classList.toggle('active',active)
    row.firstElementChild.setAttribute('aria-pressed',String(active))
  }
}
function message(msg){
  const m=el('div','message')
  m.append(icon('files'),el('span',null,msg))
  $('rows').replaceChildren(m)
  return m
}
function render(){
  const term=$('query').value.trim().toLowerCase()
  const items=entries.filter(e=>e.name.toLowerCase().includes(term))
  const count=items.filter(e=>e.directory).length
  $('count').textContent=count+' 个文件夹　 · 　'+(items.length-count)+' 个视频'
  if(!items.length){
    message(term?'当前目录没有匹配项':'此目录下没有可用视频或子文件夹')
    return
  }
  const frag=document.createDocumentFragment()
  for(const item of items){
    const folder=item.directory
    const path=[cwd,item.id||item.name].filter(Boolean).join('/')
    const row=el('div',folder?'row dir':'row')
    if(item.id)row.classList.add('absolute')
    const pick=button('pick',item.name,folder?'folder':'film',()=>folder?openFolder(path):choose(item))
    pick.append(el('span',null,item.name))
    row.append(pick,el('span','size',folder?'':size(item.size)))
    if(folder)row.append(icon('right'))
    else{
      row.dataset.file=item.name
      const action=button('icon','选中并复制直链','link',async()=>{
        if((selected!==path||!info)&&!await choose(item))return
        if(selected===path)copyURL()
      })
      row.append(action)
    }
    frag.append(row)
  }
  $('rows').replaceChildren(frag)
  highlight()
}
function breadcrumbs(){
  $('back').disabled=!cwd
  const parts=cwd?cwd.split('/'):[]
  const bar=$('crumbs')
  bar.replaceChildren()
  for(let i=0;i<=parts.length;i++){
    if(i)bar.append(icon('right'))
    const name=i===1?(shareLabels.get(parts[0])||parts[0]):i?parts[i-1]:'全部共享'
    const b=button('',name,null,()=>openFolder(parts.slice(0,i).join('/')))
    b.textContent=name
    bar.append(b)
  }
  bar.scrollLeft=bar.scrollWidth
}
async function openFolder(path,initial=false){
  nav?.abort()
  const token=new AbortController()
  nav=token
  clearChoice()
  $('count').textContent=''
  $('query').value=''
  $('query').disabled=true
  cwd=path
  entries=[]
  sidecars=[]
  breadcrumbs()
  message('正在加载目录…')
  try{
    const data=await api('list',path,token.signal)
    if(token.signal.aborted)return
    const first=!defaults
    defaults=data.defaults
    if(first)reset()
    $('state').textContent='服务在线'
    $('dot').className='ok'
    $('encoder').textContent=({amf:'AMD AMF',nvenc:'NVIDIA NVENC',qsv:'Intel QSV',software:'软件编码'})[data.encoder]||data.encoder
    if(!path){
      shareLabels.clear()
      for(const item of data.items)if(item.id)shareLabels.set(item.id,item.name)
      if(initial&&data.items.length===1){
        const only=data.items[0]
        return openFolder(only.id||only.name)
      }
    }
    entries=data.items
    sidecars=data.sidecars||[]
    $('query').disabled=false
    render()
    $('rows').scrollTop=0
    const firstVideo=entries.find(e=>!e.directory)
    if(firstVideo)choose(firstVideo)
  }catch(e){
    if(token.signal.aborted)return
    if(!e.status||!path){
      $('state').textContent='连接失败'
      $('dot').className='fail'
    }
    const view=message(e.status?e.message:'无法连接到服务，请检查网络后重试')
    const actions=el('div','toolbar')
    const retry=button('light','重试','refresh',()=>openFolder(path))
    retry.append('重试')
    actions.append(retry)
    if(path){
      const back=button('light','返回全部共享','files',()=>openFolder(''))
      back.append('返回全部共享')
      actions.append(back)
    }
    view.append(actions)
  }
}
async function copyURL(){
  const field=$('url'),value=field.value
  if(!value){toast('请先检查视频和转码设置');return}
  try{
    await navigator.clipboard.writeText(value)
  }catch{
    if(value!==field.value)return
    field.focus()
    field.select()
    field.setSelectionRange(0,value.length)
    try{if(!document.execCommand('copy'))throw Error()}catch{
      toast('已选中链接，请手动复制')
      return
    }
  }
  toast('播放直链已复制')
}
function showHost(){
  $('host').textContent=decodeURI(base.replace(/^https?:\/\//,'').replace(/\/$/,''))
  $('address').title='修改直链服务地址 · '+base
  update()
}
for(const [key,args] of Object.entries(choices))makeChoice(key,args)
$('back').onclick=()=>openFolder(cwd.split('/').slice(0,-1).join('/'))
$('reload').onclick=()=>openFolder(cwd)
$('query').oninput=render
$('restore').onclick=reset
$('copyUrl').onclick=copyURL
$('audio').onchange=update
$('subtitle').onchange=()=>{
  const sub=$('subtitle')
  if(sub.value==='more'){
    sub.value=subtitleValue
    $('subtitleQuery').value=''
    renderSubtitles()
    $('subtitleDialog').showModal()
    return
  }
  subtitleValue=sub.value
  update()
}
$('subtitleQuery').oninput=renderSubtitles
$('closeSubtitles').onclick=()=>$('subtitleDialog').close()
$('url').onclick=()=>$('url').select()
$('address').onclick=()=>{
  $('badBase').hidden=true
  $('base').value=base
  $('dialog').showModal()
  $('base').select()
}
$('closeDialog').onclick=()=>$('dialog').close()
$('useCurrent').onclick=()=>{$('base').value=here.href;$('badBase').hidden=true}
$('apply').onclick=()=>{
  try{
    const u=new URL($('base').value.trim())
    if(!['https:','http:'].includes(u.protocol)||u.username||u.password||u.search||u.hash)throw Error()
    if(!u.pathname.endsWith('/'))u.pathname+='/'
    decodeURI(u.href)
    base=u.href
    showHost()
    $('dialog').close()
  }catch{$('badBase').hidden=false}
}
$('base').onkeydown=e=>{if(e.key==='Enter')$('apply').click()}
showHost()
openFolder('',true)
