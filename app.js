'use strict'
const $=id=>document.getElementById(id)
const integrated=location.pathname==='/plugins/notify/'
const states={ok:'正常',warn:'告警',down:'离线',pending:'待接入',stale:'来源失联'}
const rules=[...document.querySelectorAll('#rules input')].map(alert=>({
 alert, recovery:$(alert.id+'Recovery')
}))
let key='', devices=[], chosen=new Set(), recipients=[], dirty=false
let groups=[], current=0
function syncRecovery(){
 for(const {alert,recovery} of rules){
  const conditional=recovery.querySelector('option[value$="_sent"]')
  if(!alert.checked&&recovery.value===conditional.value)recovery.value=''
  conditional.disabled=!alert.checked
 }
}
$('rules').onchange=syncRecovery
function storeGroup(){
 const selected=[]
 for(const {alert,recovery} of rules){
  if(alert.checked)selected.push(alert.value)
  if(recovery.value)selected.push(recovery.value)
 }
 Object.assign(groups[current],{Name:$('groupName').value.trim(),Paused:!$('active').checked,
  Devices:[...chosen],Rules:selected,Cooldown:$('cooldown').valueAsNumber})
}
function drawGroups(){
 $('groups').replaceChildren()
 groups.forEach((g,i)=>{
  const tab=document.createElement('button')
  tab.type='button'
  tab.setAttribute('aria-pressed',String(i===current))
  const name=document.createElement('bdi'),size=document.createElement('small')
  name.textContent=g.Name||'未命名'
  size.textContent=g.Devices.length+' 台'+(g.Paused?' · 已暂停':'')
  tab.append(name,size)
  tab.onclick=()=>{if(i!==current&&canLeave()){selectGroup(i);$('groups').children[i].focus()}}
  $('groups').append(tab)
 })
 $('removeGroup').hidden=groups.length===1
}
function canLeave(){
 if(!$('groupName').reportValidity()||!$('cooldown').reportValidity())return false
 storeGroup()
 if(!groups[current].Name||groups.some((g,i)=>i!==current&&g.Name===groups[current].Name)){
  $('groupName').setCustomValidity('请填写不重复的组名。')
  $('groupName').reportValidity()
  return false
 }
 return true
}
function selectGroup(i){
 current=i
 const g=groups[i]
 chosen=new Set(g.Devices)
 $('groupName').value=g.Name
 $('groupName').setCustomValidity('')
 $('active').checked=!g.Paused
 $('cooldown').value=g.Cooldown
 for(const {alert,recovery} of rules){
  alert.checked=g.Rules.includes(alert.value)
  recovery.value=[...recovery.options].find(option=>g.Rules.includes(option.value))?.value||''
 }
 syncRecovery()
 $('search').value=''
 $('list').scrollTop=0
 drawGroups()
 drawTargets()
 render()
}
$('groupName').oninput=()=>{
 $('groupName').setCustomValidity('')
 groups[current].Name=$('groupName').value.trim()
 drawGroups()
}
$('active').onchange=()=>{groups[current].Paused=!$('active').checked;drawGroups()}
$('addGroup').onclick=()=>{
 if(!canLeave())return
 let n=groups.length+1
 while(groups.some(g=>g.Name==='通知组 '+n))n++
 groups.push({Name:'通知组 '+n,Devices:[],Rules:[],Recipients:[],Cooldown:10,Paused:false})
 selectGroup(groups.length-1)
 $('groupName').select()
 changed()
}
$('removeGroup').onclick=()=>{
 if(groups.length<2||!confirm('删除「'+groups[current].Name+'」的通知设置？组内设备仍保留在 Hub 中。'))return
 groups.splice(current,1)
 selectGroup(Math.min(current,groups.length-1))
 changed()
}
function picked(){
 groups[current].Devices=[...chosen]
 drawGroups()
 count()
}
async function api(method='GET', body, path='config'){
 const res=await fetch('api/'+path,{method,headers:{Authorization:'Bearer '+key,'Content-Type':'application/json'},body:body&&JSON.stringify(body),signal:AbortSignal.timeout(12000)})
 if(res.status===401&&integrated){sessionStorage.removeItem('pulse');location.replace('/');throw Error('登录已失效。')}
 if(res.status===401){$('login').hidden=false;$('workspace').hidden=true;key='';location.reload();throw Error('登录已失效。')}
 if(!res.ok)throw Error((await res.text()).trim()||'请求失败，请稍后再试。')
 if(res.status!==204)return res.json()
}
function hint(id,text,error=false){
 $(id).textContent=text
 $(id).classList.toggle('problem',error)
}
function filtered(){
 const q=$('search').value.trim().toLowerCase()
 return devices.filter(d=>[d.Name,d.Origin,d.Service,d.Region].join(' ').toLowerCase().includes(q))
}
function count(){
 const shown=filtered(), n=shown.filter(d=>chosen.has(d.ID)).length
 $('count').textContent='已选 '+chosen.size+' / '+devices.length
 $('all').disabled=!shown.length
 $('all').checked=shown.length>0&&n===shown.length
 $('all').indeterminate=n>0&&n<shown.length
 $('reset').disabled=!chosen.size
}
function render(){
 const list=$('list'),previous=document.activeElement,focusID=list.contains(previous)?previous.value:null
 const scroll=list.scrollTop
 const memberships=new Map()
 groups.forEach((g,i)=>{
  if(i===current)return
  for(const id of g.Devices){
   if(!memberships.has(id))memberships.set(id,[])
   memberships.get(id).push('「'+g.Name+'」')
  }
 })
 list.replaceChildren()
 for(const d of filtered()){
  const label=document.createElement('label')
  label.innerHTML='<input type="checkbox"><span><bdi></bdi><small></small></span><em></em>'
  const [box,name,detail,state]=label.querySelectorAll('input,bdi,small,em')
  box.value=d.ID
  const others=memberships.get(d.ID)
  box.checked=chosen.has(d.ID)
  box.onchange=()=>{box.checked?chosen.add(d.ID):chosen.delete(d.ID);picked()}
  name.textContent=d.Name
  detail.textContent=[d.Origin||'本地',d.Service,d.Region].filter(Boolean).join(' · ')
  if(others)detail.textContent+=' · 其他组：'+others.join('、')
  state.textContent=states[d.State]||'未知'
  state.className=d.State
  list.append(label)
  if(focusID===d.ID)box.focus({preventScroll:true})
 }
 if(!list.children.length)list.textContent=devices.length?'没有匹配的设备，请调整搜索内容。':'暂无可选设备，请先在 Hub 中接入服务器。'
 list.scrollTop=scroll
 count()
}
function drawTargets(){
 const list=$('targets'),group=groups[current]
 list.replaceChildren()
 if(!recipients.length)list.textContent='请先在上方添加接收人。'
 for(const r of recipients){
  const label=document.createElement('label'),box=document.createElement('input'),name=document.createElement('span')
  box.type='checkbox'
  box.checked=group.Recipients.includes(r.ID)
  box.onchange=()=>{group.Recipients=group.Recipients.filter(id=>id!==r.ID);if(box.checked)group.Recipients.push(r.ID)}
  name.textContent=r.Name.trim()||'未命名接收人'
  if(r.Topic.trim()){
   const topic=document.createElement('small')
   topic.textContent='群组 · '+r.Topic.trim()
   name.append(topic)
  }
  label.append(box,name)
  list.append(label)
 }
}
function drawRecipients(){
 const list=$('recipients')
 list.replaceChildren()
 for(const r of recipients){
  const row=$('recipientTemplate').content.firstElementChild.cloneNode(true)
  const [name,token,topic]=row.querySelectorAll('input')
  const [test,custom,remove]=row.querySelectorAll('button'),status=row.querySelector('p')
  name.value=r.Name
  topic.value=r.Topic
  token.value=r.Token
  if(r.saved){token.required=false;token.placeholder='已保存，输入新值可替换'}
  row.oninput=()=>{
   r.Name=name.value;r.Topic=topic.value;r.Token=token.value
   status.textContent=''
   drawTargets()
  }
  remove.onclick=()=>{
   const used=groups.filter(g=>g.Recipients.includes(r.ID))
   if((used.length||r.saved)&&!confirm('移除「'+(r.Name||'未命名接收人')+'」？'+(used.length?'同时从 '+used.length+' 个通知组取消勾选。':'')+'保存后生效。'))return
   for(const g of used)g.Recipients=g.Recipients.filter(id=>id!==r.ID)
   recipients=recipients.filter(x=>x!==r)
   row.remove()
   drawTargets()
   changed()
  }
  custom.onclick=()=>{
   if(!name.reportValidity()||!token.reportValidity()||!topic.reportValidity())return
   openCustom(recipientPayload(r),status)
  }
  test.onclick=async()=>{
   if(!name.reportValidity()||!token.reportValidity())return
   const target=recipientPayload(r)
   if(target.Topic&&!confirm('向 PushPlus 群组「'+target.Topic+'」发送测试通知？'))return
   test.disabled=true
   status.className=''
   status.textContent='正在发送…'
   try{
    await api('POST',target,'test')
    status.textContent='PushPlus 已受理，请在微信中确认。'
   }catch(e){status.className='problem';status.textContent=e.message}
   finally{test.disabled=false}
  }
  list.append(row)
 }
}
function openCustom(target,status){
 const dialog=$('custom'),form=$('compose'),send=$('sendCustom'),cancel=$('cancelCustom')
 const title=$('subject'),body=$('content')
 form.reset()
 $('destination').textContent='发送给 '+target.Name+(target.Topic?' · 群组「'+target.Topic+'」全体成员':' · 个人微信')
 const update=()=>{
  $('length').textContent=body.value.length+' / 2000'
  $('customError').textContent=''
  send.disabled=!title.value.trim()||!body.value.trim()
 }
 form.oninput=update
 update()
 cancel.onclick=()=>dialog.close()
 dialog.oncancel=e=>{if(cancel.disabled)e.preventDefault()}
 dialog.onclose=()=>{form.reset();form.onsubmit=null}
 form.onsubmit=async e=>{
  e.preventDefault()
  if(send.disabled)return
  send.disabled=cancel.disabled=title.readOnly=body.readOnly=true
  send.textContent='发送中…'
  $('customError').textContent=''
  try{
   await api('POST',{Target:target,Title:title.value.trim(),Content:body.value.trim()},'custom')
   status.className=''
   status.textContent='PushPlus 已受理自定义通知「'+title.value.trim()+'」。'
   dialog.close()
  }catch(err){
   $('customError').textContent=err.name==='TimeoutError'||err instanceof TypeError?'未能确认发送结果，请先查看推送记录或微信，避免重复发送。':err.message
  }finally{
   send.disabled=cancel.disabled=title.readOnly=body.readOnly=false
   send.textContent='确认发送'
  }
 }
 dialog.showModal()
}
function recipientPayload(r){
 return {ID:r.ID,Name:r.Name.trim(),Token:r.Token.trim(),Topic:r.Topic.trim()}
}
$('addRecipient').onclick=()=>{
 const r={ID:Array.from(crypto.getRandomValues(new Uint8Array(16)),n=>n.toString(16).padStart(2,'0')).join(''),Name:'',Topic:'',Token:''}
 recipients.push(r)
 drawRecipients()
 drawTargets()
 $('recipients').lastElementChild.querySelector('input').focus()
 changed()
}
function update(data,initial){
 const {Config:c,Status:s}=data
 if(initial){
  $('workspace').hidden=false
  groups=c.Groups.map(g=>({...g,Devices:g.Devices||[],Rules:g.Rules||[],Recipients:g.Recipients||[]}))
  $('enabled').checked=c.Enabled
  recipients=data.Recipients.map(r=>({...r,Token:'',saved:true}))
  drawRecipients()
  dirty=false
  hint('feedback',c.Enabled?'推送已启用':'推送未启用')
 }
 devices=s.Devices||[]
 for(const id of groups.flatMap(g=>g.Devices))if(!devices.some(d=>d.ID===id))devices.push({ID:id,Name:'已移除的设备',Service:id,Origin:'未同步'})
 if(initial)selectGroup(0)
 else render()
 $('sync').textContent=s.Synced?'同步于 '+new Date(s.Synced*1000).toLocaleTimeString('zh-CN',{hour12:false}):'等待 Hub 同步'
 $('problem').textContent=s.Problem||''
 $('last').textContent=s.Last?'最近发送 · '+s.Last:'启用后仅推送新变化，已有异常不会补发。'
}
$('login').onsubmit=async e=>{
 e.preventDefault()
 key=$('key').value.trim()
 const error=$('login').querySelector('p.problem')
 try{
  update(await api(),true)
  $('login').hidden=true
  $('settings').hidden=$('logout').hidden=false
  $('key').value=''
  error.textContent=''
 }catch(err){error.textContent=err.message}
}
$('logout').onclick=()=>{
 if((dirty||policyDirty)&&!confirm('退出登录会放弃未保存的更改，继续吗？'))return
 dirty=policyDirty=false
 if(integrated){sessionStorage.removeItem('pulse');location.replace('/')}
 else location.reload()
}
async function start(){
 if(!integrated){$('login').hidden=false;return}
 key=sessionStorage.getItem('pulse')
 if(!key){location.replace('/');return}
 $('back').hidden=$('logout').hidden=false
 try{
  update(await api(),true)
  $('settings').hidden=false
 }catch{
  $('login').hidden=false
  $('login').querySelector('h1').textContent='通知中心暂不可用'
  $('login').querySelector('p').textContent='请返回运行概览，检查插件状态后重试。'
  $('login').querySelector('label').hidden=$('login').querySelector('button').hidden=true
 }
}
start()
$('search').oninput=render
$('search').onkeydown=e=>{if(e.key==='Enter'&&!e.isComposing&&e.keyCode!==229)e.preventDefault()}
function changed(){dirty=true;hint('feedback','有未保存的更改')}
$('settings').oninput=e=>{if(e.target!==$('search'))changed()}
$('all').onchange=()=>{
 for(const d of filtered())$('all').checked?chosen.add(d.ID):chosen.delete(d.ID)
 picked()
 render()
}
$('reset').onclick=()=>{chosen.clear();picked();render();changed()}
$('settings').onsubmit=async e=>{
 e.preventDefault()
 if(!canLeave())return
 const body={Config:{Enabled:$('enabled').checked,Groups:groups},Recipients:recipients.map(recipientPayload)}
 $('settings').inert=true
 hint('feedback','正在保存…')
 try{
  await api('PUT',body)
  recipients=body.Recipients.map(r=>({...r,Token:'',saved:true}))
  drawRecipients()
  drawTargets()
  dirty=false
  hint('feedback',body.Config.Enabled?'已保存，启用 '+groups.filter(g=>!g.Paused).length+' 个通知组':'已保存，推送已关闭')
 }catch(err){hint('feedback',err.message,true)}
 finally{$('settings').inert=false}
}
window.onbeforeunload=e=>{if(dirty||policyDirty){e.preventDefault();e.returnValue=true}}
setInterval(async()=>{
 if(!key||document.hidden||$('settings').hidden)return
 try{update(await api(),false)}catch(err){$('problem').textContent=err.message}
},15000)

let policyDirty=false,policy=null,cursor='',query='',historyRequest=0
function showPage(history){
 $('settings').hidden=history
 $('history').hidden=!history
 $('sync').hidden=history
 $('showSettings').setAttribute('aria-pressed',String(!history))
 $('showHistory').setAttribute('aria-pressed',String(history))
 if(history)loadHistory()
}
$('showSettings').onclick=()=>showPage(false)
$('showHistory').onclick=()=>showPage(true)
function recordRow(row){
 const el=document.createElement('details')
 el.innerHTML='<summary class="record-grid"><time></time><span><bdi></bdi><small></small></span><span class="event"></span><span class="provider"></span><em></em></summary><div class="message"><strong></strong><p></p><p></p></div>'
 const [time,device,group,event,provider,result,title,body,reason]=el.querySelectorAll('time,bdi,small,.event,.provider,em,strong,p')
 time.textContent=row.At
 device.textContent=row.Device||(row.Event==='自定义通知'?'手动发送':'手动测试')
 group.textContent=row.Group||'不属于通知组'
 event.textContent=row.Event
 provider.textContent=row.Recipient||'历史记录'
 const channel=document.createElement('small')
 channel.textContent=row.Channel+(row.Topic?' · '+row.Topic:'')
 provider.append(channel)
 result.textContent=row.Accepted?'已受理':'失败'
 result.className=row.Accepted?'ok':'down'
 title.textContent=row.Title
 body.textContent=row.Content
 reason.textContent=row.Result
 if(!row.Accepted)reason.className='problem'
 return el
}
async function loadHistory(append=false){
 const request=++historyRequest
 if(!policy)$('policy').inert=true
 const params=new URLSearchParams(query)
 if(append)params.set('before',cursor)
 else{$('rows').replaceChildren();$('more').hidden=true}
 $('more').disabled=true
 $('historyState').textContent='正在读取记录…'
 $('historyProblem').textContent=''
 try{
  const data=await api('GET',null,'history?'+params)
  if(request!==historyRequest)return
  if(!policyDirty){
   policy=data.Policy
   $('logging').checked=policy.Enabled
   $('days').value=policy.Days
  }
  $('historyProblem').textContent=data.Problem||''
  $('rows').append(...data.Rows.map(recordRow))
  cursor=data.Next
  $('more').hidden=!cursor
  const count=$('rows').childElementCount
  $('historyState').textContent=count?(cursor?'已显示 '+count+' 条':'共 '+count+' 条'):
   query?'没有符合条件的记录，请调整筛选条件。':data.Policy.Enabled?'暂无推送记录。发送测试或触发自动通知后，可在这里查看。':'日志已停用，暂无历史记录。'
 }catch(e){
  if(request===historyRequest){$('historyState').textContent='';$('historyProblem').textContent=e.message}
 }finally{
  if(request===historyRequest){$('more').disabled=false;if(policy)$('policy').inert=false}
 }
}
$('filters').onsubmit=e=>{
 e.preventDefault()
 const params=new URLSearchParams()
 for(const [name,value] of new FormData(e.target))if(value.trim())params.set(name,value.trim())
 query=params.toString()
 loadHistory()
}
$('resetHistory').onclick=()=>{$('filters').reset();query='';loadHistory()}
$('refreshHistory').onclick=()=>loadHistory()
$('more').onclick=()=>loadHistory(true)
$('policy').oninput=()=>{policyDirty=true;hint('policyStatus','日志设置尚未保存')}
$('policy').onsubmit=async e=>{
 e.preventDefault()
 const next={Enabled:$('logging').checked,Days:$('days').valueAsNumber}
 if(next.Days>0&&(policy.Days===0||next.Days<policy.Days)&&!confirm('保存后会立即清理超过 '+next.Days+' 天保留期的记录，无法恢复。继续吗？'))return
 $('policy').inert=true
 try{
  await api('PUT',next,'history')
  policy=next
  policyDirty=false
  hint('policyStatus',next.Enabled?(next.Days?'已保存，保留最近 '+next.Days+' 天的记录。':'已保存，永久保留推送记录。'):'已停用日志，推送继续运行。')
  await loadHistory()
 }catch(e){hint('policyStatus',e.message,true)}
 finally{$('policy').inert=false}
}
