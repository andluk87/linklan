'use strict';
let access='';let state={};let page=0;let session=0;
const $=id=>document.getElementById(id);
const base=new URL('.',document.currentScript.src);
async function request(path,body){const started=session;const r=await fetch(new URL('admin/'+path,base),{method:body?'POST':'GET',cache:'no-store',headers:{'Content-Type':'application/json',Authorization:'Bearer '+access},body:body?JSON.stringify(body):undefined});const v=await r.json();if(started!==session)throw Error('Сеанс изменился');if(!r.ok){if(r.status===401)lock();throw Error(v.error||'Ошибка сервера')}return v}
function message(s){$('message').textContent=s}
function lock(){session++;clearServerLog();access='';$('login').hidden=false;$('content').hidden=true;$('members-panel').hidden=true;$('token').value=''}
$('login').onsubmit=async e=>{e.preventDefault();const started=++session;access=$('token').value.trim();$('token').value='';try{await refresh();$('login').hidden=true;$('content').hidden=false}catch(e){if(started===session)lock();if(!access)message(e.message)}};
function button(cell,label,fn){const b=document.createElement('button');b.textContent=label;b.onclick=async()=>{b.disabled=true;try{await fn();await refresh()}catch(e){message(e.message)}finally{b.disabled=false}};cell.append(b)}
async function manage(kind,item,action,extra={}){return request('manage',{kind,id:item.id,action,...extra})}
function render(target,items,kind,columns){const root=$(target);root.replaceChildren();const table=document.createElement('table');const head=table.createTHead().insertRow();for(const [key,label] of columns){const th=document.createElement('th');th.textContent=label;head.append(th)}if(kind){const th=document.createElement('th');th.textContent='Действия';head.append(th)}const body=table.createTBody();const filter=$('search').value.toLowerCase();for(const item of items){if(filter&&!JSON.stringify(item).toLowerCase().includes(filter))continue;const row=body.insertRow();for(const [key] of columns){row.insertCell().textContent=(typeof item[key]==='boolean'?(item[key]?'Да':'Нет'):String(item[key]??'—'))}if(!kind)continue;const cell=row.insertCell();button(cell,item.blocked?'Разблокировать':'Заблокировать',()=>request('block',{kind,id:item.id,blocked:!item.blocked}));button(cell,'Переименовать',()=>{const name=prompt('Новое имя',item.name);if(name!==null)return manage(kind,item,'rename',{name})});button(cell,'Отключить',()=>{if(confirm('Завершить активные подключения?'))return manage(kind,item,'disconnect')});if(kind==='user')button(cell,'Сменить пароль',()=>passwordDialog(kind,item));if(kind==='user')button(cell,item.admin?'Снять права':'Администратор',()=>{if(confirm('Изменить права пользователя?'))return manage(kind,item,'role',{admin:!item.admin})});if(kind==='network'){button(cell,'Сменить пароль',()=>passwordDialog(kind,item));button(cell,'Режим доступа',()=>{const mode=prompt('Режим: approval (одобрение), invite (приглашение), private (закрытая сеть)',item.mode);if(mode!==null)return manage(kind,item,'mode',{mode})});button(cell,'Владелец',()=>{const owner=prompt('ID нового пользователя-владельца',item.owner_id);if(owner!==null&&confirm('Передать права владельца сети?'))return manage(kind,item,'owner',{owner})});button(cell,'Описание',()=>{const description=prompt('Описание сети',item.description);if(description!==null)return manage(kind,item,'description',{description})});button(cell,'Участники',()=>members(item));button(cell,'Лимит',()=>{const n=prompt('Максимум участников (2–253)',item.max_members);if(n!==null)return manage(kind,item,'capacity',{maxmembers:Number(n)})});button(cell,'Отозвать приглашения',()=>{if(confirm('Отозвать все приглашения этой сети?'))return manage(kind,item,'revoke-invites')})}button(cell,'Удалить',()=>{if(prompt('Удаление необратимо. Для подтверждения введите имя объекта:', '')===item.name)return manage(kind,item,'delete')})}root.append(table)}
function draw(){render('users',state.users||[],'user',[['name','Имя'],['email','Email'],['id','ID'],['admin','Администратор'],['blocked','Блокировка']]);render('networks',state.networks||[],'network',[['name','Сеть'],['subnet','Подсеть'],['id','ID'],['max_members','Лимит'],['blocked','Блокировка']]);render('devices',state.devices||[],'device',[['name','Компьютер'],['user_id','Пользователь'],['online','В сети'],['id','ID'],['blocked','Блокировка']]);render('audit',state.audit||[],null,[['at','Время'],['action','Действие'],['object','Объект']]);$('relay').textContent=JSON.stringify(state.relay||{status:'Нет актуальной телеметрии'},null,2);$('previous').disabled=page===0;$('page').textContent='Страница '+(page+1);$('registration').checked=state.settings.registration_open;$('maintenance').checked=state.settings.maintenance; $('totals').textContent=JSON.stringify({totals:state.totals,services:state.services,requests:state.requests,failures:state.failures},null,2);$('overview').textContent=`Версия ${state.version} · Онлайн в выборке: ${state.online_in_page}\nRelay: ${state.relay_address}\nSTUN: ${state.stun_address}`}
async function refresh(){state=await request('state?page='+page);draw();message('Обновлено: '+new Date().toLocaleTimeString())}
$('reload').onclick=()=>refresh().catch(e=>message(e.message));$('search').oninput=draw;$('logout').onclick=()=>{lock();state={};for(const id of ['users','networks','devices','audit','relay','overview'])$(id).replaceChildren();message('Введите токен администратора')};$('export').onclick=()=>{const url=URL.createObjectURL(new Blob([JSON.stringify(state,null,2)],{type:'application/json'}));const a=document.createElement('a');a.href=url;a.download='LinkLAN-admin-state.json';a.click();setTimeout(()=>URL.revokeObjectURL(url),1000)};

async function members(network){const list=await request('members?network='+encodeURIComponent(network.id));$('members-title').textContent='Участники: '+network.name;const root=$('members');root.replaceChildren();for(const item of list){const row=document.createElement('p');row.textContent=item.name+' · '+(item.ip||'без IP')+' · '+item.status+' ';for(const [action,label] of [['approve','Одобрить'],['block','Заблокировать'],['remove','Удалить']]){if(action==='approve'&&item.status==='approved')continue;button(row,label,async()=>{if(confirm(label+' участника '+item.name+'?')){await request('member',{network:network.id,device:item.id,action});await members(network)}})}root.append(row)}$('members-panel').hidden=false}

$('previous').onclick=()=>{if(page>0){page--;refresh().catch(e=>message(e.message))}};$('next').onclick=()=>{page++;refresh().catch(e=>message(e.message))};$('settings').onsubmit=async e=>{e.preventDefault();try{await request('settings',{registration_open:$('registration').checked,maintenance:$('maintenance').checked});await refresh()}catch(e){message(e.message)}};

$('create-user').onsubmit=async e=>{e.preventDefault();const f=e.currentTarget;const fields=new FormData(f);try{await request('create',{kind:'user',data:Object.fromEntries(fields)});f.reset();await refresh()}catch(e){message(e.message)}};
$('create-network').onsubmit=async e=>{e.preventDefault();const f=e.currentTarget;const data=Object.fromEntries(new FormData(f));try{await request('create',{kind:'network',data});f.reset();await refresh()}catch(e){message(e.message)}};

let passwordTarget=null;
function passwordDialog(kind,item){passwordTarget={kind,item};$('new-password').value='';$('password-title').textContent='Смена пароля: '+item.name;$('password-dialog').showModal()}
$('password-cancel').onclick=()=>{$('new-password').value='';passwordTarget=null;$('password-dialog').close()};$('password-form').onsubmit=async e=>{e.preventDefault();if(!passwordTarget)return;const {kind,item}=passwordTarget;const password=$('new-password').value;$('new-password').value='';$('password-dialog').close();passwordTarget=null;try{await manage(kind,item,'password',{password});await refresh()}catch(e){message(e.message)}};

$('password-dialog').addEventListener('close',()=>{$('new-password').value='';passwordTarget=null});

// The downloadable report is separate from the admin state (users, IPs, etc.).
const logLabels = {
    vpn_started: 'VPN подключён', vpn_replaced: 'Сеанс VPN заменён',
    vpn_ended: 'VPN отключён', vpn_missing: 'Сеанс VPN истёк или завершён',
    vpn_changed: 'Сеанс VPN изменился', ws_opened: 'WebSocket открыт',
    ws_closed: 'WebSocket закрыт', auth_rejected: 'Ошибка авторизации',
    access_denied: 'Доступ запрещён', rate_limited: 'Превышен лимит запросов',
    request_rejected: 'Запрос отклонён', postgres_unavailable: 'PostgreSQL недоступен',
    redis_unavailable: 'Redis недоступен', service_unavailable: 'Сервис временно недоступен',
    server_error: 'Ошибка сервера'
};
let logReport = null;
let logRequest = 0;

function clearServerLog() {
    logRequest++;
    logReport = null;
    $('server-log').open = false;
    $('log-status').textContent = '';
    $('log-rows').replaceChildren();
    $('errors-only').checked = false;
    $('download-log').disabled = true;
    $('reload-log').disabled = false;
}

function utcStamp(value) {
    return new Date(value).toISOString().slice(0, 19).replace('T', ' ');
}

function drawServerLog() {
    if (!logReport) return;
    const failed = item => item.status >= 400 || item.event.endsWith('_unavailable') ||
        ['auth_rejected', 'access_denied', 'vpn_changed'].includes(item.event);
    const events = logReport.events;
    const visible = $('errors-only').checked ? events.filter(failed) : events;
    const counts = 'Показано ' + visible.length + ' из ' + events.length + ' · Лимит ' + logReport.capacity;
    $('log-status').textContent = counts + ' · Обновлено ' + utcStamp(logReport.generated_at) + ' UTC';
    const rows = $('log-rows');
    rows.replaceChildren();
    if (!visible.length) {
        rows.textContent = events.length ? 'Ошибок нет.' : 'Событий пока нет.';
        return;
    }
    const table = document.createElement('table');
    const head = table.createTHead().insertRow();
    for (const title of ['Время UTC', 'Событие', 'HTTP', 'Запрос']) {
        const th = document.createElement('th');
        th.textContent = title;
        head.append(th);
    }
    const body = table.createTBody();
    for (const item of visible) {
        const row = body.insertRow();
        if (failed(item)) row.className = 'problem';
        row.insertCell().textContent = utcStamp(item.time);
        row.insertCell().textContent = logLabels[item.event] || item.event;
        row.insertCell().textContent = item.status;
        row.insertCell().textContent = item.action;
    }
    rows.append(table);
    rows.scrollTop = 0;
}

async function loadServerLog() {
    if (!access) return;
    const id = ++logRequest;
    logReport = null;
    $('log-rows').replaceChildren();
    $('log-status').textContent = 'Загрузка журнала…';
    $('reload-log').disabled = $('download-log').disabled = true;
    try {
        const report = await request('logs');
        if (id !== logRequest || !access) return;
        logReport = report;
        drawServerLog();
        $('download-log').disabled = false;
    } catch (error) {
        if (id === logRequest) $('log-status').textContent = 'Не удалось получить журнал. ' + error.message;
    } finally {
        if (id === logRequest) $('reload-log').disabled = false;
    }
}

$('server-log').ontoggle = () => { if ($('server-log').open) loadServerLog() };
$('reload-log').onclick = loadServerLog;
$('errors-only').onchange = drawServerLog;
$('download-log').onclick = () => {
    if (!access || !logReport) return;
    const url = URL.createObjectURL(new Blob([JSON.stringify(logReport, null, 2)], {type:'application/json'}));
    const a = document.createElement('a');
    a.href = url;
    a.download = 'LinkLAN-server-' + utcStamp(logReport.generated_at).replace(/[: ]/g, '-') + 'Z.json';
    a.click();
    setTimeout(() => URL.revokeObjectURL(url), 1000);
};
