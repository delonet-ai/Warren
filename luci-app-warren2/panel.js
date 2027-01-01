'use strict';
// Both LuCI and the offline design preview use the same renderer.
// Dynamic values are inserted as text, including all rpcd responses.
function mountWarren(host, api) {
    const root = host.attachShadow({mode:'open'});
    const el = (tag, cls, ...children) => {
        const node = document.createElement(tag);
        if (cls) node.className = cls;
        node.append(...children.filter(x => x != null));
        return node;
    };
    const css = api.css ? el('link') : el('style', '', api.styles);
    if (api.css) { css.rel='stylesheet'; css.href=api.css; }
    const app = el('div','app');
    root.append(css,app);
    const icons = {
        groups:'M3 3h7v7H3zM14 3h7v7h-7zM3 14h7v7H3zM14 14h7v7h-7z',
        logo:'M2 5l5 14h2l3-8 3 8h2l5-14M9 5l3 6 3-6',
        home:'M3 3h7v7H3zM14 3h7v7h-7zM3 14h7v7H3zM14 14h7v7h-7z',
        exits:'M4 9a3 3 0 1 0 0 6 3 3 0 1 0 0-6M7 12h3c5 0 1-7 6-7h5m-3-3 3 3-3 3M10 12c5 0 1 7 6 7h5m-3-3 3 3-3 3',
        ai:'M10 3q0 8-8 9 8 1 8 9 1-8 9-9-8-1-9-9M19 2v6m-3-3h6',
        rules:'M3 6h5m4 0h9M3 12h11m4 0h3M3 18h5m4 0h9M8 4h4v4H8zM14 10h4v4h-4zM8 16h4v4H8z',
        lists:'M9 5h12M9 12h12M9 19h12M3 5h1M3 12h1M3 19h1',
        users:'M2 18h11M3 15V5h15v3M15 10h6v11h-6zM18 18v.1M6 21h4',
        services:'M3 3h18v7H3zM3 14h18v7H3zM6 6h2M6 17h2',
        peers:'M9 2h6v6H9zM2 16h6v6H2zM16 16h6v6h-6zM12 8v4H5v4m7-4h7v4',
        health:'M2 12h5l3-8 4 16 3-8h5',
        system:'M3 4h7v7H3zM14 4h7v7h-7zM3 15h7v6H3zM17.5 14v7m-3.5-3.5h7',
        setup:'M4 20 17 7m-4 4 3 3M7 4v5M4.5 6.5h5M19 14v6m-3-3h6M17 2v4m-2-2h4',
        shield:'M12 2 3 6v5q1 8 9 11 8-3 9-11V6zM8 12l3 3 5-6',
        arrow:'M5 12h14m-5-5 5 5-5 5', refresh:'M20 9A8 8 0 1 0 19 17M20 3v6h-6',
        globe:'M2 12a10 10 0 1 0 20 0 10 10 0 1 0-20 0M2 12h20M12 2q-9 10 0 20 9-10 0-20',
        router:'M4 13V4m16 9V4M2 13h20v7H2zM6 16.5h.2m3 0h.2m3 0h.2M8 7q4-4 8 0m-6 3q2-2 4 0',
        search:'M3 10a7 7 0 1 0 14 0 7 7 0 1 0-14 0m12 5 6 6',
        check:'M4 12l5 5L20 6', clock:'M2 12a10 10 0 1 0 20 0 10 10 0 1 0-20 0M12 6v6l4 2',
        lock:'M5 10h14v11H5zM8 10V7a4 4 0 0 1 8 0v3M12 14v3',
        warn:'M12 3 2 21h20zM12 9v5m0 3v.3', down:'M4 16v5h16v-5M12 3v13m-5-5 5 5 5-5'
    };
    function icon(name) {
        const s=document.createElementNS('http://www.w3.org/2000/svg','svg');
        s.setAttribute('viewBox','0 0 24 24');s.setAttribute('aria-hidden','true');
        const p=document.createElementNS(s.namespaceURI,'path');
        p.setAttribute('d',icons[name]);s.append(p);return s;
    }
    const box=(cls,...kids)=>el('div',cls,...kids);
    const text=(v,cls)=>el('span',cls,String(v));
    const hint=v=>el('p','hint',v);
    const title=(v,k)=>el('h3','',k?icon(k):null,v);
    const btn=(txt,fn,cls='',im)=>{
        const n=el('button',cls,im?icon(im):null,txt);
        n.type='button';n.onclick=fn;return n;
    };
    const badge=(txt,tone='')=>text(txt,'badge '+tone);
    const num=x=>Number(x).toLocaleString('ru-RU');
    const names={home:'Обзор',groups:'Группы',exits:'Выходы',ai:'AItools',rules:'Правила',lists:'Списки',users:'Устройства и AWG',services:'VPS и службы',peers:'Роутеры',health:'Диагностика',system:'Система',setup:'Мастер запуска'};
    const phase={block:'Блокировка',exclusion:'Исключение',override:'Личная выборка',priority:'Приоритет',device:'Устройство',normal:'Общее правило'};
    const kind={'domain-suffix':'Домен и поддомены','domain-exact':'Точное имя','domain-regex':'Шаблон','ipv4-cidr':'IPv4 / CIDR'};
    const groupName=id=>{
        const name=d.groups.find(g=>g.id===id)?.name;
        return name&&name!==id?name:id===d.priority_group?'AItools':id===d.probe_group?'Общий пул':id;
    };
    const custom=g=>g.id!==d.priority_group&&g.id!==d.probe_group;
    const exits=()=>d.catalog||d.groups.flatMap(g=>g.members.map(id=>({id,group:g.id,via:d.via[id]})));
    const pathLabels={direct:'VLESS Direct',hop:'Hop',reverse:'Reverse'};
    const pathSummary=g=>g.mode==='follow'?'Общий пул · совместное переключение':g.mode==='vivpn'?'Cisco · только разрешённые устройства':g.members.map(id=>g.path_kinds?pathLabels[g.path_kinds[id]]+' · '+id:id).join(' → ')+(g.path_kinds?(g.auto_return?' · автовозврат':' · удерживать резерв'):'');
    const failoverModes={paths:'Пути VPS',priority:'Резерв по приоритету',latency:'Резерв по задержке'};
    const selectionName=g=>g.mode==='follow'?'Зависимая группа':g.mode==='vivpn'?'ViVPN':g.path_kinds?'Пути VPS':failoverModes[g.failover]||(g.mode==='urltest'?'Автовыбор':'Ручной выбор');
    const gate=id=>id===d.priority_group?d.priority_gate:d.group_gates?.[id];
    const label=r=>r.action==='direct'?'Напрямую':r.action==='block'?'Блокировка':groupName(r.group_ref||r.group);
    let d, page='home', last, busy=false, first=true, step=0, error='', request=0;
    const go=k=>{page=k;step=0;render();if(app.getBoundingClientRect().top<0)app.scrollIntoView({block:'start'});};
    const link=(v,k)=>btn(v,()=>go(k),'link','arrow');
    const card=(...kids)=>el('section','card',...kids);
    const row=(a,b,c)=>box('row',box('grow',el('b','',a),b?(typeof b==='string'?hint(b):b):null),c);
    const active=(v=d)=>v.enabled && v.runtime_healthy && v.guard_present && v.capture_present && v.wan_up && v.fw4_present && v.observation_valid && !v.pending && v.protection==='active' && !v.plan_error;
    // An explicitly closed Cisco gate is a valid result of applying a profile.
    // Keep showing the warning. An unknown gate still needs an observation.
    const closedVPN=(v,g)=>g.mode==='vivpn'&&v.group_gates?.[g.id]==='blocked';
    const ready=(v,afterApply=false)=>active(v)&&v.boot_protection_valid&&v.aligned&&
        (!v.priority_group||v.priority_gate==='enabled')&&(v.groups||[]).every(g=>
            (g.id===v.probe_group&&!g.failover)||g.id===v.priority_group||
            v.group_gates?.[g.id]==='enabled'||(afterApply&&closedVPN(v,g)));
    const fullDnsWarning='Если клиент сохранил реальный IP, Warren учитывает видимое имя в TLS и QUIC на порту 443. Без имени или при скрытом имени доменное исключение может не сработать. Обновите DNS через роутер и подключитесь заново.';
    function tests(){
        return [['WAN',d.observation_valid?d.wan_up:null,'Состояние внешнего интерфейса'],
            ['Firewall',d.observation_valid?d.fw4_present:null,'Штатная таблица fw4'],
            ['Защита от обхода',d.guard_present,'Правила блокировки прямой пересылки IPv4 и IPv6'],
            ['Перехват',d.capture_present,'TProxy и перенаправление DNS'],
            ['Mihomo',d.engine_ready,d.engine],
            ['Готовность маршрута',d.runtime_healthy,'Поколение, процесс, таблица маршрутов, DNS и кэш'],
            ['Кэш FakeIP',d.cache_identity_valid,'Привязка файла к активному поколению'],
            ['Защита при загрузке',d.boot_protection_valid,'Конфликтов конфигурации · '+d.conflicts],
            ['Локальный DNS',d.dns_ready,'Ответ FakeIP от Mihomo на локальный запрос.'],
            ['Общий выход',active()&&['enabled','blocked'].includes(gate(d.probe_group))?gate(d.probe_group)==='enabled':null,'Состояние управляемого выхода после проверки адреса по HTTPS и UDP']];
    }
    const state=v=>v==null?badge('Нет данных'):v?badge('В норме','good'):badge('Проверить','warn');
    const info=(a,b)=>box('note',icon('lock'),box('',el('b','',a),hint(b)));
    const unavailable=()=>d.observation_valid&&!d.wan_up?'WAN недоступен':!active()?'Маршрут не подтверждён':'';
    function routeMap(){
        const paths=[['Напрямую','globe',unavailable()||'Через WAN','direct'],['Общий пул','exits',unavailable()||(gate(d.probe_group)==='blocked'?'Заблокировано':d.selected[d.probe_group]||'Нет выбора'),'general']];
        if(d.priority_group) paths.push(['AItools','ai',unavailable()||(d.priority_gate==='blocked'?'Заблокировано':d.priority_gate==='enabled'?d.selected[d.priority_group]||'Нет выбора':'Нет данных'),'ai']);
        const graph=box('map',box('device',box('icon',icon('users')),el('b','','Клиент'),text(d.managed_sources?.[0]||'—','mono')),
            box('wire'),box('device hub',box('icon',icon('router')),el('b','','Warren'),text(d.interfaces?.join(', ')||'—','mono')));
        const branches=box('branches');
        const lines=document.createElementNS('http://www.w3.org/2000/svg','svg');
        lines.setAttribute('viewBox','0 0 100 180');lines.setAttribute('preserveAspectRatio','none');
        paths.forEach(([name,key,out,tone],idx)=>{
            const y=90+(idx-(paths.length-1)/2)*62;
            const p=document.createElementNS(lines.namespaceURI,'path');
            p.setAttribute('d','M0 90 C55 90 38 '+y+' 100 '+y);
            p.setAttribute('class',tone);lines.append(p);
            branches.append(btn(box('branch',box('icon '+tone,icon(key)),box('grow',el('b','',name),text(out,'mono')),icon('arrow')),()=>go(key==='globe'?'health':key),'path'));
        });
        graph.append(lines,branches);
        const mode=d.rules.some(r=>r.phase==='device')?'Профиль устройства':'Раздельная маршрутизация';
        return card(box('line',title('Карта маршрутов'),badge(active()?mode:'Схема профиля','blue')),graph,
            box('caption',icon('shield'),text('Выбор Mihomo на момент снимка. Внешний IP проверяется отдельно.')));
    }
    const groupOptions=()=>Object.fromEntries(d.groups.map(g=>[g.id,groupName(g.id)]));
    function routeSummary(trace){
        const r=trace.conditional||trace.decision;
        if(!r?.action)return 'Недостаточно данных';
        return (trace.conditional?'Условно · ':'')+label(r)+' ('+r.rule_id+')';
    }
    function effects(plan){
        if(!plan.effects?.length)return null;
        return card(title('Маршруты до и после','rules'),
            hint('Примеры по правилам профиля. Для подсети проверяется первый IP без имени, для суффикса — сам домен. Условный маршрут действует, если недостающие данные остаются неизвестны.'),
            ...plan.effects.map(e=>{
                const matches=e.after.matches||[],before=e.before.matches||[];
                const overlap=matches.length>1||before.length>1;
                return row(e.entry+' · '+kind[e.kind],box('grow',
                    text(routeSummary(e.before)+' → '+routeSummary(e.after)),
                    overlap?hint('По порядку до правки · '+(before.join(' → ')||'—')):null,
                    overlap?hint('После · '+(matches.join(' → ')||'—')):null),
                    overlap?badge(e.after.conflict?'Разные маршруты':'Пересечение',e.after.conflict?'warn':'blue'):null);
            }));
    }
    function checker(){
        const domain=el('input'),ip=el('input'),out=box('result');
        domain.placeholder='chatgpt.com';ip.placeholder='IPv4, если известен';
        domain.maxLength=253;ip.maxLength=15;
        out.setAttribute('role','status');
        const run=el('button','primary',icon('search'),'Проверить');
        const form=el('form','probe',el('label','','Домен',domain),el('label','','IP назначения',ip),run);
        form.onsubmit=async ev=>{
            ev.preventDefault();
            if(!domain.value.trim()&&!ip.value.trim()){domain.focus();out.replaceChildren(hint('Укажите домен или IP.'));return;}
            run.disabled=true;out.replaceChildren(hint('Сверяю с правилами…'));
            try{
                const reply=await api.explain(domain.value.trim(),ip.value.trim());
                if(!reply?.decision||reply.plan_revision!==d.plan_revision)throw Error();
                const r=reply.decision;
                const restricted=r.group_ref&&gate(r.group_ref)==='blocked';
                out.replaceChildren(box('answer',icon('exits'),box('grow',el('b','',r.state==='matched'?label(r)+(restricted?' · заблокировано':''):'Недостаточно данных'),
                    hint((r.rule_id?'Правило '+r.rule_id+' · ':'')+'план №'+reply.plan_revision+' · '+r.reason))),
                    reply.conditional?hint((domain.value.trim()?'Без IP назначения':'Только по IP, без имени')+' · '+routeSummary(reply).replace('Условно · ','')):null,
                    !domain.value.trim()?hint('По общему IP нельзя определить сайт. Если имя известно, проверьте его вместе с IP.'):null,
                    r.uncertain_rules?.length?hint('Не хватает данных для правил · '+r.uncertain_rules.join(', ')):null,
                    reply.conflict?box('alert','Правила задают разные маршруты. Действует первое совпадение с учётом доступных данных.'):null,
                    ...(reply.matches||[]).map((id,i)=>{
                        const rule=d.rules.find(x=>x.id===id);
                        return rule?row(id,phase[rule.phase]+' → '+label(rule),badge(i?'Ниже по порядку':reply.conditional?'Условно':'Сработает',i?'':'blue')):null;
                    }));
            }catch{out.replaceChildren(hint('Не удалось проверить. Уточните адрес и обновите состояние.'));}
            finally{run.disabled=false;}
        };
        return card(title('Куда пойдёт запрос?','search'),hint('Проверка по правилам профиля без обращения к сайту.'),form,out);
    }
    function home(){
        const sum=d.lists.reduce((v,x)=>v+x.count,0);
        const stats=box('stats');
        for(const [key,name,value,sub] of [
            ['exits','Выходы',exits().filter(v=>!v.transit).length,'Групп · '+d.groups.length],
            ['lists','Списки',d.lists.length,'Записей · '+num(sum)],
            ['rules','Правила',d.rules.length,'По порядку обработки'],
            ['health','Защита',d.guard_present?'Включена':'Проверить',d.boot_protection_valid?'Автозапуск защищён':'Проверьте автозапуск']]){
            stats.append(btn(box('stat',box('line',text(name),icon(key)),el('strong','',String(value)),text(sub,'small')),()=>go(key),'metric'));
        }
        const status=card(box('line',title('Состояние'),link('Все проверки','health')),
            ...[0,4,8,7,...(gate(d.probe_group)?[9]:[])].map(i=>{const [a,v]=tests()[i];return row(a,'',state(v));}));
        const extra=d.groups.filter(custom);
        const summary=box('stack');
        if(api.services)queueMicrotask(async()=>{
            try{
                const b=(await api.services())?.backup;
                if(!b?.ready||!b.policy)return;
                summary.replaceChildren(card(box('line',title('Резервные копии','system'),api.servicePlan?action('Управление',backupPage):null),
                    ...backupSummary(b)));
            }catch{summary.replaceChildren(hint('Не удалось получить состояние копий.'));}
        });
        return [stats,routeMap(),summary,...(extra.length?[card(box('line',title('Группы сервисов','groups'),link('Все группы','groups')),...extra.map(groupRow))]:[]),box('two',checker(),status)];
    }
    const writable=()=>api.prepare && api.commit && api.entries && (d.fresh || d.editable);
    const field=(label,input,note)=>el('label','field',text(label),input,note?text(note,'small'):null);
    const input=(placeholder='',value='',type='text')=>{
        const x=el(type==='multiline'?'textarea':'input');
        if(type!=='multiline')x.type=type;
        x.spellcheck=false;x.autocomplete='off';x.placeholder=placeholder;x.value=value;
        return x;
    };
    const area=(example='',value='')=>input(example,value,'multiline');
    const secret=()=>input('vless://…','','password');
    const pick=(options,initial)=>{
        const x=el('select');
        for(const [value,name] of Object.entries(options)){
            const item=el('option','',name);item.value=value;x.append(item);
        }
        if(initial!==undefined)x.value=initial;
        return x;
    };
    const addresses=x=>x.value.trim().split(/[\s,]+/).filter(Boolean);
    const action=(name,fn)=>btn(name,fn,'secondary');
    const identityHint='Строчные латинские буквы, цифры и дефис. Начните с буквы.';
    const ipHint='Внешние адреса после выхода из туннеля. До 16 IPv4 через запятую.';
    const linkHint='VLESS Reality · TCP · IPv4 · Chrome. Ссылка хранится только на роутере.';
    const aiDefaults='chatgpt.com\nopenai.com\nclaude.ai\nanthropic.com';
    const newList=(id,phase,text,kind='domain-suffix')=>({id,phase,text,kind,op:'create'});

    // A rejected change is different from a lost response. Never retry a write.
    function checked(reply){
        if(reply?.code==='stale_state'||reply?.code==='stale_review')throw reply;
        return reply;
    }
    // Keep draft controls in this view only. No URL state, storage or background writes.
    function editor(name){
        const main=app.querySelector('main');
        const body=box('stack'),message=box('message'),actions=box('actions');
        message.setAttribute('role','status');
        const cancel=action('Отмена',render);
        const show=(parts,buttons)=>{
            body.replaceChildren(...parts.filter(x=>x!=null));
            actions.replaceChildren(...buttons,...(d.fresh?[]:[cancel]));
            message.replaceChildren();
        };
        main.replaceChildren(box('head',el('h2','',name),badge(d.fresh?'Новая установка':'Ревизия '+d.revision,'blue')),body,message,actions);
        if(api.preview)main.prepend(box('demo',page==='services'||page==='users'?'ДЕМО · Только учебные данные.':'ДЕМО · Только учебные данные. Вместо ссылки введите слово «пример».'));
        if(main.getBoundingClientRect().top<0)main.scrollIntoView();
        let waiting=false;
        async function run(task){
            if(waiting)return;
            waiting=true;app.inert=true;
            message.textContent='Пожалуйста, подождите…';
            try{await task();}
            catch(e){
                if(e?.code==='stale_state'||e?.code==='stale_review'){
                    const changed=e.code==='stale_state';
                    message.textContent=changed?'Состояние изменилось. Правки не применены. При загрузке профиля несохранённые правки будут сброшены.':
                        'Подтверждение устарело или заменено в другой вкладке. Правки не применены. Вернитесь назад и проверьте их заново.';
                    message.append(action('Загрузить актуальный профиль',()=>refresh()));
                    return;
                }
                message.textContent=typeof e==='string'?e:'Нет подтверждённого ответа. Обновите состояние перед повтором.';
                if(typeof e!=='string'||actions.querySelector('button.primary:disabled'))message.append(action('Обновить состояние',()=>refresh()));
            }
            finally{app.inert=false;waiting=false;}
        }
        const review=(make,back)=>btn('Проверить изменения',()=>run(async()=>{
            const change=make();
            const payload=JSON.stringify({...change,sequence:d.sequence});
            if(new TextEncoder().encode(payload).length>24576)throw 'Изменения больше 24 КиБ. Добавьте строки частями.';
            if(change.single_point?.sources.length)message.textContent='Загружаю и проверяю выбранные подписки…';
            const plan=checked(await api.prepare(payload));
            if(!plan?.token)throw plan?.error||'Проверка не пройдена. Проверьте соединение и права.';
            const save=btn(plan.apply?'Применить и проверить':'Сохранить профиль',()=>run(async()=>{
                save.disabled=true;
                const result=checked(await api.commit(payload,plan.token));
                if(result?.job){
                    message.textContent='Проверяю маршрут и внешний IP…';
                    await waitJob(result.job);
                }else if(!result?.saved)throw result?.error||'Результат неизвестен. Обновите состояние без повторной записи.';
                if(!plan.apply){page='setup';step=0;}
                await refresh(false,result?.job&&!error?plan.revision:null);
            }),'primary','shield');
            const verbs={move:'Перенести',create:'Создать',replace:'Заменить',add:'Добавить строки',remove:'Убрать строки',delete:'Удалить с правилом'};
            show([...(d.fresh?[wizardSteps(3)]:[]),card(title('Проверка профиля №'+plan.revision,'rules'),
                row('Клиент',change.device?.source||plan.managed_sources.join(', '),badge(change.device?.peer?'AWG':'IPv4')),
                change.device?row('Права',deviceSummary(change.device)):null,
                change.device?deviceEffects(change.device):null,
                change.selection?row(change.selection.id,'Из '+change.selection.from+' → '+groupName(change.selection.group),badge(num(change.selection.entries.length)+' записей')):null,
                change.rule_order?row('Новый порядок',change.rule_order.join(' → ')):null,
                ...(change.lists||[]).map(x=>row(x.id,verbs[x.op]+(x.phase?' · '+phase[x.phase]:''),badge(x.op==='delete'?'Удаление':num(plan.lists.find(l=>l.id===x.id)?.count||0)+' записей'))),
                ...(change.single_point?.sources||[]).map(id=>row(sources[id],'Общий выход · раз в неделю',
                    badge(num(plan.lists.filter(l=>l.id===id||l.id===id+'-ip').reduce((sum,l)=>sum+l.count,0))+' записей','blue'))),
                ...(change.feed?[row(change.feed.id,feedOps[change.feed.op]+(change.feed.phase?' · '+destination()[change.feed.phase]+' · '+schedule[change.feed.hours]+(change.feed.via==='wan'?' · WAN':' · Общий выход'):''),badge('+'+num(plan.feed.added)+' / −'+num(plan.feed.removed),'blue')),
                    plan.feed.samples?.length?el('pre','entries',plan.feed.samples.join('\n')):null,
                    plan.feed.removed?box('alert','После удаления записей часть запросов может пойти напрямую.'):null]:[]),
                ...(change.exits||[]).map(x=>row(x.id,x.server?'Новый IPv4 сервера · '+x.server:x.remove?'Удалить выход':(x.group==='transit'?'Транзит':x.via?'Через '+x.via:'Без транзита'),badge(x.remove?'Удаление':'VLESS'))),
                ...(change.routing?.assignments||[]).map(a=>row(a.list_ref,groupName(d.rules.find(r=>r.list===a.list_ref)?.group)+' → '+groupName(a.group_ref))),
                ...(change.routing?.groups||[]).map(g=>row(g.id,g.op==='delete'?'Удалить группу':g.expected_egress_ipv4s?'Допустимые IPv4 · '+g.expected_egress_ipv4s.join(', '):'Обновить группу')),
                ...(change.routing?.groups||[]).filter(g=>g.geo).map(g=>row('Страны · '+g.id,(g.geo.countries.join(', ')||'Снять фильтр')+(g.geo.catalog?' · включая свободные выходы':''))),
                ...(change.routing?.groups||[]).filter(g=>g.path_policy?.paths.length).map(g=>row('Пути · '+g.id,g.path_policy.paths.map(x=>pathLabels[x.kind]+' · '+x.endpoint+' ('+x.ipv4+')').join(' → '),badge(g.path_policy.auto_return?'Автовозврат':'Удерживать резерв'))),
                ...plan.groups.map(g=>row(g.name&&g.name!==g.id?g.name:g.id===plan.priority_group?'AItools':g.id===plan.probe_group?'Общий пул':g.id,g.members.join(', '),badge(g.mode==='select'?'Выбран '+g.members[0]:selectionName(g),'blue'))),
                ...(change.groups||[]).filter(g=>g.allowed).map(g=>row('Допустимые IPv4 · '+(g.group==='ai'?'AItools':'общие'),g.allowed.join(', '))),
                change.full!=null?row('Режим',change.single_point?'Один выход · вся сеть по спискам':change.full?'Полный туннель клиента':'По спискам'):null,
                change.full?box('alert',fullDnsWarning):null,
                ...(change.groups||[]).filter(g=>g.mode==='urltest').map(g=>row('Проверка выходов',g.interval_seconds+' с · тайм-аут '+g.timeout_ms+' мс')),
                change.dns?row('Начальный DNS',change.dns):null,
                change.dns?row('DNS для запросов',change.upstream||change.dns):null),
                effects(plan),
                card(title('Перед сохранением','shield'),
                    plan.replace_staged?box('alert','Новая версия заменит ранее подготовленный профиль. Основой служит активная версия.'):null,
                    hint(plan.apply?'Клиент кратковременно потеряет соединение. При неудаче Warren попробует вернуть предыдущий маршрут. При сбое восстановления защита закроет трафик.':'Маршруты останутся выключенными до отдельного подтверждения запуска.'),
                    hint('Транзит IPv6 блокируется на всём br-lan. Проверка действительна пять минут.'))],
                [action('Назад',back),save]);
        }),'primary','arrow');
        return {run,show,review,message};
    }

    const wizardSteps=i=>box('steps',...['Клиент','Выходы','Списки','Проверка'].map((s,k)=>text((k+1)+' · '+s,k===i?'chosen':'')));
    function resolverFields(dns,upstream){
        return box('fields',field('DNS для профиля',dns,'Начальный IPv4 DNS вне роутера.'),
            field('DNS для запросов',upstream,'IPv4 или https://IPv4/dns-query. Если пусто, используется начальный DNS.'));
    }
    function editDNS(){
        const f=editor('Настройка DNS'),dns=input('IPv4 DNS'),upstream=input('https://9.9.9.9/dns-query');
        const draw=()=>f.show([card(resolverFields(dns,upstream))],[f.review(()=>{
            if(!dns.value.trim())throw 'Введите начальный IPv4 DNS.';
            return {dns:dns.value.trim(),upstream:upstream.value.trim()};
        },draw)]);
        f.run(async()=>{
            const data=checked(await api.entries(d.sequence,'',0,'',''));
            if(!data?.dns||!data.upstream)throw 'Для редактирования нужен один начальный DNS и один DNS для запросов.';
            dns.value=data.dns;upstream.value=data.upstream===data.dns?'':data.upstream;
            draw();
        });
    }
    function invitation(f,link,ip,name){
        if(!api.servicePlan||!api.serviceRun||api.preview)return null;
        const details=el('details','stack',el('summary','','Подключить выходы по приглашению'));
        const code=input('W2.…','','password');
        code.autocomplete='off';
        const choices=box('stack'),saved=box('actions');
        function request(body){
            return f.run(async()=>{
                choices.replaceChildren();
                const payload=JSON.stringify(body);
                const plan=checked(await api.servicePlan(payload));
                if(!plan?.token)throw 'Не удалось подготовить подключение.';
                const catalog=checked(await api.serviceRun(payload,plan.token))?.directory;
                if(!catalog?.Exits?.length)throw 'Персональный каталог недоступен.';
                code.value='';f.message.textContent='';
                choices.append(hint('Версия '+catalog.Revision+'. Выберите выход для подстановки. Маршруты изменятся только после проверки и подтверждения профиля.'));
                for(const x of catalog.Exits){
                    choices.append(row(x.Name,'Конечный IPv4 · '+x.Exit,action('Выбрать',()=>{
                        link.value=x.Link;
                        if(ip)ip.value=x.Exit;
                        if(name&&!name.value)name.value=x.Name;
                        choices.replaceChildren();
                        details.open=false;
                        f.message.textContent='Подставлено подключение '+x.Name+'. Проверьте настройки перед применением.';
                    })));
                }
            });
        }
        details.append(hint('Принимайте код только от знакомого владельца. Первое подключение привяжет этот роутер к каталогу. Удалённое управление не выдаётся.'),
            field('Одноразовый код',code),action('Активировать приглашение',()=>request({directory:'join',code:code.value.trim()})),
            action('Мои подключения',()=>f.run(async()=>{
                const ids=checked(await api.services())?.directories||[];
                saved.replaceChildren(...ids.map(id=>action('Обновить каталог · '+id.slice(0,8),()=>request({directory:'refresh',id}))));
                if(!ids.length)saved.append(hint('Сохранённых подключений пока нет.'));
                f.message.textContent='';
            })),saved,choices);
        return details;
    }
    function firstProfile(){
        const f=editor('Создание профиля');
        const client=input('IPv4 устройства'),dns=input('IPv4 DNS','1.1.1.1'),upstream=input('https://9.9.9.9/dns-query');
        const mode=pick({single:'Один выход · вся сеть по спискам',split:'Только по спискам',full:'Полный туннель клиента'},'split');
        const single=()=>mode.value==='single';
        const base=['inside','meta','telegram','cloudflare'].map(id=>{
            const check=input('','','checkbox');check.checked=true;
            return {id,check};
        });
        const directIP=area('203.0.113.8/32');
        const lan=input('','','checkbox');
        let previousLAN=false;
        lan.onchange=()=>{previousLAN=lan.checked;client.disabled=lan.checked;};
        mode.onchange=()=>{
            lan.checked=single()||previousLAN;
            lan.disabled=single();client.disabled=lan.checked;
            stepAt(0);
        };
        const link=secret(),ip=input('IPv4 общего выхода'),relay=secret();
        const ai=input('','','checkbox'),aiLink=secret(),aiIP=input('IPv4 выхода AItools'),aiDomains=area('',aiDefaults);
        const proxy=area('example.org'),direct=area('Локальные сервисы'),block=area('Нежелательные домены'),cidr=area('203.0.113.0/24');
        const aiSection=box('fields',field('Ссылка AItools',aiLink),field('Разрешённые IPv4 AItools',aiIP,ipHint));
        aiSection.hidden=true;ai.onchange=()=>{aiSection.hidden=!ai.checked;};
        function change(){
            const exits=[{id:'main',group:'general',link:link.value}];
            const groups=[{group:'general',mode:'select',allowed:addresses(ip)}],lists=[];
            if(!single()&&relay.value){exits[0].via='bridge';exits.push({id:'bridge',group:'transit',link:relay.value});}
            if(!single()&&ai.checked){
                exits.push({id:'ai-main',group:'ai',link:aiLink.value});
                groups.push({group:'ai',mode:'select',allowed:addresses(aiIP)});
                lists.push(newList('ai-domains','priority',aiDomains.value));
            }
            for(const [id,role,x] of [['proxy','normal',proxy],['direct','exclusion',direct],['blocked','block',block],['proxy-ip','normal',cidr],['direct-ip','exclusion',directIP]]){
                if(x.value.trim())lists.push(newList(id,role,x.value,id.endsWith('-ip')?'ipv4-cidr':'domain-suffix'));
            }
            const selected=single()?base.filter(x=>x.check.checked).map(x=>x.id):[];
            if(mode.value!=='full'&&!selected.length&&!proxy.value.trim()&&!cidr.value.trim())throw 'Укажите домены или IPv4 для общего выхода.';
            return {...(single()?{single_point:{sources:selected}}:{}),client:lan.checked?d.prefix:client.value.trim(),dns:dns.value.trim(),upstream:upstream.value.trim(),full:mode.value==='full',exits,groups,lists};
        }
        function stepAt(i){
            const steps=wizardSteps(i);
            const pages=[
                card(title('Локальная сеть','router'),row(d.prefix,'Роутер '+d.lan+' · br-lan',badge('NanoPi','blue')),
                    el('label','ack',lan,'Вся сеть '+d.prefix+' · включая новые устройства DHCP'),
                    field('IPv4 клиента',client,'Для одного устройства закрепите адрес в DHCP OpenWrt.'),resolverFields(dns,upstream),
                    field('Режим маршрутизации',mode),single()?info('Один выход для всей сети','Только выбранные домены и сети пойдут через VPS. Исключения и остальные адреса идут через провайдера. Транзит IPv6 закрыт.'):hint('В полном туннеле весь TCP и UDP выбранных клиентов идёт через общий выход, кроме исключений и локальной сети. Транзит IPv6 закрывается на всём br-lan.')),
                box('stack',card(title('Основной выход','exits'),invitation(f,link,ip),field('Ссылка VLESS Reality',link,linkHint),
                    field('Разрешённые IPv4',ip,single()?'Один конечный адрес. Для Hop укажите адрес выхода, даже если вход находится в другой стране.':ipHint),single()?hint('Для первого запуска нужен рабочий выход. После перезагрузки Warren откроет его только после проверки HTTPS и UDP.'):field('Ссылка транзитного узла · необязательно',relay,'Добавьте второй VLESS Reality, если основной выход доступен через промежуточный VPS.')),
                    single()?null:card(title('AItools','ai'),el('label','ack',ai,'Отдельный выход для сервисов ИИ'),aiSection,
                        hint('Для AItools нужен другой внешний IP. При отказе этого выхода приоритетный трафик блокируется.'))),
                box('stack',single()?card(title('Базовые подписки','down'),
                        hint('Первая загрузка идёт напрямую через WAN при проверке профиля. Затем Warren проверяет обновления раз в неделю через общий выход и хранит рабочую копию.'),
                        ...base.map(({id,check})=>el('label','ack',check,sources[id]+(id==='inside'?' · домены':' · домены и сети IPv4'))),
                        hint('Сети Cloudflare могут включать другие сайты. Можно снять все флажки и использовать только свои записи.')):null,
                    card(title('Куда направлять трафик','lists'),single()?hint('Личные списки сохраняются при обновлениях. Сначала блокировки, затем исключения, затем общий выход. Указывайте по одной записи в строке. Домен включает поддомены.'):hint('По одной записи в строке. Домен включает поддомены. Сначала проверяются блокировки и исключения, затем AItools и общие правила.'),
                    box('fields',field('Через общий выход',proxy),field('IPv4 / CIDR общего выхода',cidr),field('Напрямую',direct),field('IPv4 / CIDR напрямую',directIP),field('Блокировать',block)),
                    !single()&&ai.checked?field('Домены AItools',aiDomains,'Пример можно полностью заменить.'):null))
            ];
            f.show([steps,pages[i]],[...(i?[action('Назад',()=>stepAt(i-1))]:[]),i<2?btn('Дальше',()=>{
                if(!i&&((!lan.checked&&!client.value.trim())||!dns.value.trim())){f.message.textContent='Нужны адрес клиента и DNS.';return;}
                if(i===1&&(!link.value||!ip.value.trim()||!single()&&ai.checked&&(!aiLink.value||!aiIP.value.trim()))){f.message.textContent='Заполните ссылку и внешний IP каждого выхода.';return;}
                if(i===1&&single()&&addresses(ip).length!==1){f.message.textContent='Укажите один конечный IPv4.';return;}
                stepAt(i+1);
            },'primary','arrow'):f.review(change,()=>stepAt(2))]);
        }
        stepAt(0);
    }

    const sources={inside:'Russia Inside',telegram:'Telegram',meta:'Meta',cloudflare:'Cloudflare','google-ai':'Google AI',
        'ai-global':'MetaCubeX · AI вне Китая','ai-cn':'MetaCubeX · AI Китая','ai-ru':'MetaCubeX · AI России',voice:'ChatGPT Voice',
        'domain-suffix':'По HTTPS · домены и поддомены','domain-exact':'По HTTPS · точные имена','ipv4-cidr':'По HTTPS · IPv4 CIDR'};
    const schedule={0:'Вручную',6:'Каждые 6 часов',12:'Каждые 12 часов',24:'Раз в сутки',168:'Раз в неделю'};
    const feedOps={add:'Подключить',settings:'Настроить',refresh:'Обновить сейчас',restore:'Вернуть из предыдущего профиля',detach:'Оставить как личные списки',remove:'Удалить вместе со списками'};
    const destination=()=>({normal:'Общий выход',...(d.priority_group?{priority:'AItools'}:{})});
    const feedOf=id=>(d.feeds||[]).find(x=>x.parts.includes(id));
    const when=ts=>new Date(ts*1000).toLocaleString('ru-RU',{dateStyle:'short',timeStyle:'short'});
    function subscriptions(){
        const all=d.feeds||[];
        return card(box('line',title('Подписки','down'),badge(all.length+' / 16')),
            hint('Подключите домены и сети из каталога или по HTTPS. Личные списки обновляются отдельно.'),
            ...all.map(x=>{
                const last=x.attempt||{};
                const state={failed:'Сбой обновления',review:'Нужна проверка',updated:'Обновлено',unchanged:'Без изменений'}[last.result];
                const warning=['failed','review'].includes(last.result);
                const count=d.lists.filter(l=>x.parts.includes(l.id)).reduce((n,l)=>n+l.count,0);
                return row(x.id+' · '+sources[x.source],schedule[x.hours]+' · '+num(count)+' записей · '+(state||'Снимок')+' '+when(last.at||x.updated),
                    writable()?box('actions',action('Маршрут',()=>assignFeed(x)),action('Управлять',()=>editFeed(x))):badge(warning?'Проверить':schedule[x.hours],warning?'warn':'blue'));
            }),
            writable()&&all.length<16?box('actions',btn('Подключить подписку',()=>editFeed(),'primary','down')):null);
    }
    function assignFeed(item){
        const f=editor('Маршрут подписки · '+item.id);
        const parts=item.parts.map(id=>{
            const check=input('','','checkbox');
            const rule=d.rules.find(r=>r.list===id);
            return {id,check,group:rule?.group};
        });
        const mixed=new Set(parts.map(p=>p.group)).size>1;
        const target=pick(groupOptions(),parts[0].group);
        const all=input('','','checkbox');all.checked=!mixed;
        all.onchange=()=>parts.forEach(p=>p.check.checked=all.checked);
        all.onchange();
        for(const p of parts)p.check.onchange=()=>all.checked=parts.every(v=>v.check.checked);
        function draw(){
            f.show([card(title('Части подписки','lists'),
                hint('Личные выборки сохранят свои группы. Невыбранные части останутся на текущих маршрутах.'),
                mixed?box('alert','Части уже направлены в разные группы. Выберите, какие назначения заменить.'):null,
                el('label','ack',all,'Все части'),
                ...parts.map(p=>row(el('label','ack',p.check,p.id),groupName(p.group))),
                field('Новая группа',target))],[f.review(()=>{
                    const assignments=parts.filter(p=>p.check.checked&&p.group!==target.value).map(p=>({list_ref:p.id,group_ref:target.value}));
                    if(!assignments.length)throw 'Выберите части и другую группу.';
                    return {routing:{assignments}};
                },draw)]);
        }
        draw();
    }
    function editFeed(item){
        const f=editor(item?'Подписка · '+item.id:'Новая подписка');
        const source=pick(sources,item?.source||'inside'),name=input('my-feed','inside'),url=input('https://example.org/list.txt');
        const op=pick(item?Object.fromEntries(Object.entries(feedOps).filter(([k])=>k!=='add')):{add:feedOps.add});
        const via=pick({wan:'WAN роутера',...(d.enabled?{general:'Общий выход'}:{})},item?.via||(d.enabled?'general':'wan'));
        const hours=pick(schedule,String(item?.hours??168)),role=pick(destination(),item?.phase||'normal');
        const external=field('Адрес файла',url,'Публичный HTTPS без параметров и авторизации. По одной записи в строке, до 1 МиБ.');
        const note=hint('');
        const settings=card(title(item?'Расписание':'Маршрут и расписание','rules'),
            box('fields',item?hint('Для назначения групп откройте «Маршрут» у подписки.'):field('Куда направлять трафик',role),
                field('Как скачивать',via,'Используется начальный DNS профиля. При отказе общего выхода загрузка через WAN не выполняется.'),
                field('Проверять обновления',hours,'Даже при сбое действует последняя рабочая копия. Для паузы выберите «Вручную».')),
            hint('Изменения активного профиля могут прервать соединения. Удаления и крупные изменения требуют проверки.'));
        const actionNote=hint('');
        function toggle(){
            const custom=Object.hasOwn(kind,source.value);
            external.hidden=!custom;
            note.textContent=custom?'Домен без пути или адрес с длиной префикса.':'Источник · '+(source.value==='voice'?'OpenAI':source.value.startsWith('ai-')?'MetaCubeX':'itdoginfo')+
                (['telegram','meta','cloudflare'].includes(source.value)?' · Домены и подсети загружаются вместе.':'');
            settings.hidden=!['settings','add'].includes(op.value);
            actionNote.textContent=({refresh:'Получим свежую копию и покажем разницу перед применением.',
                restore:'Вернётся содержимое подписки из предыдущего профиля. Расписание будет приостановлено.',
                detach:'Записи и правила сохранятся. Дальше вы сможете редактировать их вручную.',
                remove:'Списки и их правила будут удалены. Проверьте, куда пойдут запросы.'})[op.value]||'';
        }
        source.onchange=()=>{
            name.value=Object.hasOwn(kind,source.value)?'':source.value;
            role.value=d.priority_group&&['ai-global','ai-cn','ai-ru','google-ai','voice'].includes(source.value)?'priority':'normal';
            toggle();
        };
        op.onchange=toggle;
        function make(){
            const feed={id:item?.id||name.value.trim(),op:op.value};
            if(!feed.id)throw 'Укажите имя подписки.';
            if(!item){
                feed.source=source.value;
                if(!external.hidden){feed.url=url.value.trim();if(!feed.url.startsWith('https://'))throw 'Введите HTTPS-адрес списка.';}
            }
            if(!settings.hidden)Object.assign(feed,{hours:Number(hours.value),phase:role.value,via:via.value});
            return {feed};
        }
        function draw(){
            const head=item?card(title(sources[item.source],'lists'),hint('Активный снимок · '+when(item.updated)),
                item.next_check?hint('Следующая проверка · '+when(item.next_check)):null,
                ...item.parts.map(id=>row(id,groupName(d.rules.find(r=>r.list===id)?.group),badge(num(d.lists.find(x=>x.id===id)?.count||0)))),
                field('Действие с подпиской',op),actionNote):
                card(title('Источник','lists'),box('fields',field('Список или формат файла',source),field('Имя подписки',name,identityHint)),external,note);
            f.show([head,settings],[f.review(make,draw)]);
            toggle();
        }
        draw();
    }

    function editList(item){
        const attached=item&&feedOf(item.id);
        const rule=item&&d.rules.find(r=>r.list===item.id);
        const personal=!!rule?.override_of;
        const selectable=rule?.action==='route'&&!rule.scoped&&item.kind!=='domain-regex'&&d.rules.filter(r=>r.list===item.id).length===1;
        const canMove=rule?.action==='route'&&d.groups.length>1;
        const customOptions=Object.fromEntries(d.groups.filter(custom).map(g=>['custom:'+g.id,groupName(g.id)]));
        const target=pick({...destination(),...customOptions},customOptions['custom:'+rule?.group]?'custom:'+rule.group:rule?.group===d.priority_group?'priority':'normal');
        const f=editor(item?'Список · '+item.id:'Новый список');
        const name=input('my-domains'),type=pick(kind),role=pick({normal:'Общий выход',exclusion:'Напрямую',block:'Заблокировать',...(d.priority_group?{priority:'AItools'}:{})});
        const op=pick({...(personal?{release:'Вернуть выбранные записи',delete:'Вернуть источнику всю выборку'}:attached?{}:{add:'Добавить строки',remove:'Убрать строки',replace:'Заменить весь список',delete:'Удалить список вместе с правилами'}),...(canMove?{move:'Перенести в другую группу'}:{}),
            ...(selectable&&!personal?{select:'Создать личную выборку'}:{})});
        const move=field('Назначить группе',target);
        const lines=area('По одной записи в строке'),file=input('','','file');
        file.accept='.txt,text/plain';
        file.onchange=()=>f.run(async()=>{
            const doc=file.files[0];if(!doc)return;
            if(doc.size>23000)throw 'Файл больше 23 КБ. Добавьте строки частями.';
            lines.value=await doc.text();f.message.textContent='';
        });
        const contents=box('stack',field('Записи',lines,'Указывайте домены без https:// или IPv4 с длиной префикса.'),field('Загрузить текстовый файл',file,'До 23 КБ, UTF-8. Содержимое появится в поле выше.'));
        const view=card(),pages=[],selected=new Set(),counter=badge('Выбрано · 0','blue');
        const filter=input('Поиск по всем записям');
        filter.maxLength=253;
        const compatible=d.lists.filter(l=>item&&item.kind!=='domain-regex'&&l.kind!=='domain-regex'&&item.id!==l.id&&(l.kind==='ipv4-cidr')===(item.kind==='ipv4-cidr'));
        const other=pick({'':'Все записи',...Object.fromEntries(compatible.map(l=>[l.id,l.id]))});
        other.onchange=search;
        const compare=compatible.length?field('Пересечение со списком',other):null;
        let query='';
        const selectionID=input('my-selection'),selectionGroup=pick(groupOptions(),rule?.group);
        const copy=box('fields',field('Имя выборки',selectionID,identityHint),field('Группа для выборки',selectionGroup));
        const release=hint('Личная копия исчезнет. Маршрут определят оставшиеся правила, включая актуальную версию источника.');
        function search(){pages.length=0;query=filter.value.trim();load(0);}
        filter.onkeydown=e=>{if(e.key==='Enter'){e.preventDefault();search();}};
        function load(offset){
            f.run(async()=>{
                const v=checked(await api.entries(d.sequence,item.id,offset,query,other.value));
                if(!v?.entries)throw v?.error||'Не удалось получить список.';
                const rows=box('entries');
                v.entries.forEach((value,i)=>{
                    if(other.value){
                        const name=item.kind==='ipv4-cidr'?'':value,ip=name?'':value.split('/')[0];
                        const result=hint('');
                        rows.append(row(value,result,action('Маршрут',()=>f.run(async()=>{
                            const trace=await api.explain(name,ip);
                            if(!trace?.decision||trace.plan_revision!==d.plan_revision)throw 'Обновите профиль.';
                            result.textContent=routeSummary(trace)+' · '+(trace.matches||[]).join(' → ');
                            f.message.textContent='';
                        }))));
                        return;
                    }
                    if(!selectable){rows.append(el('div','',value));return;}
                    const check=input('','','checkbox');
                    check.checked=selected.has(value);
                    check.onchange=()=>{
                        if(check.checked)selected.add(value);else selected.delete(value);
                        counter.textContent='Выбрано · '+selected.size;
                        if(check.checked){op.value=personal?'release':'select';op.onchange();}
                    };
                    rows.append(el('label','ack entry',check,text(value),v.missing?.includes(i)?badge('Больше нет в источнике','warn'):null));
                });
                view.replaceChildren(box('line',title('Текущие записи','lists'),badge(v.total?(offset+1)+'–'+v.next+' из '+v.total:'Нет совпадений')),
                    compare,other.value?hint('Показаны общие имена или более узкие подсети. Проверьте маршрут для имени или первого IP. Для выбора строк вернитесь к «Все записи».'):hint(kind[item.kind]+(personal?' · Источник · '+rule.override_of:selectable?' · Отметьте строки для личной выборки. Источник сохранится.':'')),
                    box('filters',filter,action('Найти',search)),rows,box('actions',selectable?counter:null,
                        offset?action('Предыдущие',()=>load(pages.pop())):null,
                        v.next<v.total?action('Следующие',()=>{pages.push(offset);load(v.next);}):null));
                f.message.textContent='';
            });
        }
        op.onchange=()=>{
            contents.hidden=!!attached||personal||['delete','move','select'].includes(op.value);
            move.hidden=op.value!=='move';copy.hidden=op.value!=='select';
            release.hidden=!personal||op.value==='move';
        };
        op.onchange();
        function make(){
            if(['select','release'].includes(op.value)&&!selected.size)throw 'Отметьте нужные записи списка.';
            if(op.value==='select')return {selection:{id:selectionID.value.trim(),from:item.id,group:selectionGroup.value,entries:[...selected]}};
            if(op.value==='release')return {lists:[{id:item.id,op:'remove',text:[...selected].join('\n')}]};
            if(item&&op.value==='move'&&target.value.startsWith('custom:'))return {routing:{assignments:[{list_ref:item.id,group_ref:target.value.slice(7)}]}};
            if(item&&op.value==='move')return {lists:[{id:item.id,op:'move',phase:target.value}]};
            const x=item?{id:item.id,op:op.value,...(op.value==='delete'?{}:{text:lines.value})}:newList(name.value.trim(),role.value,lines.value,type.value);
            return {lists:[x]};
        }
        function draw(){
            if(attached&&!canMove&&!selectable){f.show([view],[action('Управлять подпиской',()=>editFeed(attached))]);return;}
            f.show([...(item?[view]:[]),card(title('Изменения','rules'),
                item?field('Действие',op):box('stack',field('Имя списка',name,identityHint),box('fields',field('Тип записей',type),field('Назначение',role))),move,copy,release,contents)],[f.review(make,draw)]);
        }
        draw();if(item)load(0);
    }

    function changeIPAction(id){
        const node=exits().find(v=>v.id===id);
        if(!writable()||!node?.can_change_ip)return null;
        return action('Изменить IP',()=>{
            const f=editor('Изменить IP сервера'),server=input('Новый IPv4 без порта');
            function make(){
                const value=server.value.trim();
                if(!value)throw 'Введите новый IPv4 сервера.';
                return {exits:[{id,server:value}]};
            }
            function draw(){
                f.show([card(title(id,'exits'),field('Новый IPv4 сервера',server),
                    hint('Порт, ключи VLESS, транзит и группы сохранятся. Используйте эту форму, если сервер уже настроен.'),
                    node.dependents?.length?row('Через этот узел',node.dependents.join(', ')):null,
                    hint('Разрешённые IP выхода останутся прежними. Если изменился и внешний IP, проверьте ограничения группы.'))],
                    [f.review(make,draw)]);
            }
            draw();
        });
    }
    function editExit(role,id='',remove=false,settings=false){
        const ai=role==='ai',transit=role==='transit',free=role==='catalog',group=d.groups.find(g=>g.id===(ai?d.priority_group:d.probe_group));
        const f=editor(settings?'Настройки группы':remove?'Удаление выхода':id?'Замена подключения':'Новый выход');
        const name=input('my-vps',id),link=secret(),ip=input('IPv4 через запятую');
        const manual=pick(Object.fromEntries((group?.members||[]).map(x=>[x,x])));
        const mode=pick({select:'Выбрать вручную',urltest:'Автовыбор по задержке'},group?.mode);
        const selected=field('Использовать выход',manual);
        const interval=input('180',group?.interval_seconds??180,'number'),timeout=input('3000',group?.timeout_ms??3000,'number');
        interval.min=30;interval.max=86400;timeout.min=100;timeout.max=10000;
        const timing=box('fields',field('Интервал проверки, с',interval,'От 30 до 86 400'),field('Тайм-аут, мс',timeout,'От 100 до 10 000'));
        mode.onchange=()=>{selected.hidden=mode.value!=='select';timing.hidden=!selected.hidden;};mode.onchange();
        const bridges=[...new Set(Object.values(d.via))];
        const via=pick({'':'Без транзита',...Object.fromEntries(bridges.map(x=>[x,x])),'+':'Добавить транзитный узел'},d.via[id]||'');
        const relay=input('bridge'),relayLink=secret(),relayBox=box('fields',field('Имя узла',relay),field('Ссылка транзитного узла',relayLink));
        via.onchange=()=>{relayBox.hidden=via.value!=='+';};via.onchange();
        const domains=area('',aiDefaults);
        function make(){
            const changes={};
            if(!settings){
                const entry=remove?{id,remove:true}:{id:name.value.trim(),group:role,link:link.value};
                if(!id&&[...bridges,...exits().map(v=>v.id)].includes(entry.id))throw 'Имя выхода уже занято.';
                changes.exits=[entry];
                if(!transit&&!remove&&via.value){
                    entry.via=via.value;
                    if(via.value==='+'){
                        entry.via=relay.value.trim();
                        if([...bridges,...exits().map(v=>v.id)].includes(entry.via))throw 'Имя транзита уже занято.';
                        changes.exits.push({id:entry.via,group:'transit',link:relayLink.value});
                    }
                }
                if(!transit&&d.via[id]&&d.via[id]!==entry.via&&Object.values(d.via).filter(v=>v===d.via[id]).length===1)
                    changes.exits.push({id:d.via[id],remove:true});
            }
            if(!transit&&!free){
                const g={group:role,allowed:addresses(ip)};
                if(settings){
                    g.mode=mode.value;
                    if(g.mode==='select')g.member=manual.value;
                    else{
                        if(!interval.value||!timeout.value||!interval.checkValidity()||!timeout.checkValidity())throw 'Проверьте интервал и тайм-аут.';
                        g.interval_seconds=interval.valueAsNumber;g.timeout_ms=timeout.valueAsNumber;
                    }
                }
                changes.groups=[g];
            }
            if(ai&&!group)changes.lists=[newList('ai-domains','priority',domains.value)];
            return changes;
        }
        function draw(){
            f.show([card(title(transit?'Транзит':free?'Каталог выходов':ai?'AItools':'Общий пул',ai?'ai':'exits'),
                settings?box('stack',box('fields',field('Режим выбора',mode),selected),timing):remove?hint('Выход '+id+' будет удалён из каталога.'):
                box('stack',id?row(id,'Для замены введите новую ссылку.'):field('Имя выхода',name,identityHint),free?invitation(f,link,null,name):null,field('Ссылка VLESS Reality',link,linkHint),
                    transit?null:field('Транзит',via),transit?null:relayBox),
                transit||free?null:field('Разрешённые IPv4 всей группы',ip,ipHint+' При замене или удалении уберите устаревшие адреса.'),
                ai&&!group?field('Первый список AItools',domains):null)],[f.review(make,draw)]);
        }
        draw();
        if(!transit&&!free&&group)f.run(async()=>{
            const data=checked(await api.entries(d.sequence,'',0,'',''));
            if(!data?.[role])throw 'Не удалось прочитать разрешённые адреса. Обновите состояние.';
            ip.value=data[role].join(', ');f.message.textContent='';
        });
    }
    function switchMode(){
        const full=!d.rules.some(r=>r.phase==='device');
        const f=editor('Маршрутизация устройства');
        function draw(){
            f.show([card(title(full?'Включить полный туннель':'Вернуться к спискам','rules'),
                hint(full?'После проверки правил остальной трафик клиента пойдёт через общий пул.':'После проверки правил остальной трафик клиента пойдёт напрямую.'),
                full?box('alert',fullDnsWarning):null)],[f.review(()=>({full}),draw)]);
        }
        draw();
    }


    function groupRow(g){
        const status=gate(g.id);
        const temporary=g.geo&&d.temporary_groups?.[g.id];
        const text=unavailable()||(g.id===d.probe_group&&!g.failover?'Основная':status==='blocked'?'Заблокировано':temporary?'Исключение':status==='enabled'?(g.geo&&d.temporary_groups?.[g.id]===undefined?'Нет проверки':'Разрешено'):'Нет данных');
        return row(groupName(g.id),g.id+(active()&&d.selected[g.id]&&status!=='blocked'?' · '+d.selected[g.id]:''),badge(text,text==='Разрешено'?'good':active()&&g.id===d.probe_group?'blue':'warn'));
    }
    function groupScreen(){
        return [card(box('line',title('Группы маршрутизации','groups'),badge(d.groups.length)),
            hint('Выберите готовые выходы и привяжите списки. Блокировки и прямые исключения всегда выполняются первыми.'),
            box('actions',writable()?btn('Создать группу',()=>editPool(),'primary','groups'):null,link('Каталог выходов','exits'))),
            box('group-grid',...d.groups.map(g=>{
                const lists=d.rules.filter(r=>r.list&&r.group===g.id).map(r=>r.list);
                return card(groupRow(g),
                    row(selectionName(g),pathSummary(g),g.failover&&writable()?action('Проверки резерва',()=>showGeo(g)):null),
                    g.geo?row('Страны · '+g.geo.countries.join(', '),g.geo.catalog?'Пул и свободные выходы':'Только пул группы',writable()?action('География выходов',()=>showGeo(g)):null):null,
                    row('Списки',lists.join(', ')||'Пока нет назначений'),
                    writable()?box('actions',action('Изменить группу',()=>editPool(g)),
                        custom(g)?action('Удалить группу',()=>removePool(g)):null):null);
            }))];
    }
    function showGeo(g){
        const f=editor((g.failover?'Проверки резерва · ':'География выходов · ')+groupName(g.id));
        const reasons={stale:'Проверка устарела',tcp:'Нет ответа HTTPS',udp:'Нет ответа UDP',mismatch:'Адреса расходятся',unapproved:'IPv4 вне списка',country:'Другая страна',unknown:'Страна неизвестна'};
        const kinds={grant:'Исключение выдано',revoke:'Исключение отозвано',blocked:'Группа закрыта',opened:'Группа открыта',switch:'Смена маршрута',error:'Сбой управления'};
        const causes={...reasons,priority:'Возврат на приоритетный путь',manual:'Вручную',initial:'Первая проверка',restored:'Путь восстановлен',expired:'Срок истёк',ip_changed:'Изменился IP',country_changed:'Изменилась страна',missing:'Выход отсутствует',policy:'Смена профиля или движка',reset:'Повторная проверка состояния',restart:'Перезапуск службы',network:'Потеря сети или защиты',guard_lost:'Остановлен контроль срока',selector:'Выбор в Mihomo изменился',controller:'Нет подтверждения Mihomo'};
        function history(s){
            const c=s.counters;
            return card(title('История группы','rules'),
                c?row('Проверок выходов · '+num(c.checks),'С повтором · '+num(c.retries)+' · ответ после повтора · '+num(c.recovered)+' · без пары ответов · '+num(c.failed)):null,
                hint('Счётчики с запуска профиля или службы. Последние 24 события хранятся до перезагрузки роутера.'),
                s.history_unsaved?box('alert','Не удалось сохранить историю в памяти роутера.'):null,
                ...(s.history||[]).map(v=>row(kinds[v.kind]||'Событие',[new Date(v.at).toLocaleString('ru-RU'),causes[v.reason],[v.from,v.to].filter(Boolean).join(' → ')].filter(Boolean).join(' · '))));
        }
        const reload=()=>f.run(async()=>{
            const s=(checked(await api.entries(d.sequence,'',0,'','')))?.geo?.[g.id];
            const buttons=[action('Обновить данные',reload)];
            if(s){
                (d.temporary_groups??={})[g.id]=!!s.temporary;
                d.selected[g.id]=s.active;
                if(g.id===d.priority_group)d.priority_gate=s.active?'enabled':'blocked';
                else (d.group_gates??={})[g.id]=s.active?'enabled':'blocked';
            }
            if(!s?.samples?.length){
                f.show([card(hint('Нет свежих данных. После запуска профиля дождитесь проверки выходов.')),...(s?[history(s)]:[])],buttons);return;
            }
            function confirm(v){
                const unknown=input('','','checkbox');
                const minutes=pick({'5':'5 минут','15':'15 минут','60':'60 минут'},'5');
                const apply=btn(v?'Подтвердить исключение':'Подтвердить отзыв',()=>f.run(async()=>{
                    if(v&&!v.country&&!unknown.checked)throw 'Подтвердите неизвестную страну.';
                    const change=v?{exit:v.exit,ip:v.ip,country:v.country||'',minutes:Number(minutes.value),allow_unknown:unknown.checked}:{revoke:true};
                    const payload=JSON.stringify({sequence:d.sequence,geo_action:{group:g.id,nonce:s.nonce,...change}});
                    const plan=checked(await api.prepare(payload));
                    if(!plan?.token)throw plan?.error||'Обновите проверку.';
                    const result=checked(await api.commit(payload,plan.token));
                    if(!result?.saved)throw result?.error||'Обновите состояние.';
                    showGeo(g);
                }),'primary','shield');
                f.show([card(title(v?'Временное исключение':'Досрочный отзыв','shield'),
                    v?row(v.exit+(d.via[v.exit]?' · через '+d.via[v.exit]:''),v.ip+' · '+(v.country||'Страна неизвестна')):row('Выход',s.temporary),
                    v?field('Срок действия',minutes):null,
                    v&&!v.country?el('label','ack',unknown,'Разрешаю выход с неизвестной страной'):null,
                    box('alert','Текущие соединения группы будут закрыты. После отзыва Warren вернёт обычные ограничения. Если подходящего выхода нет, группа будет заблокирована.'))],
                    [apply,action('Назад',reload)]);
            }
            const timer=badge('','warn');
            f.show([card(row(g.geo?'Разрешённые страны':selectionName(g),g.geo?.countries.join(', ')||g.members.join(' → '),badge(s.active||'Закрыто',s.active?'good':'warn')),
                s.checking?row('Проверяем '+s.checking,'До решения около '+s.countdown+' с · обновите данные для проверки'):null,
                s.since?row('Выход активен с',new Date(s.since).toLocaleString('ru-RU')):null,
                s.control?row('Последняя диагностика · TLS dns.google',s.control==='ok'?'Есть ответ':'Без подтверждения'):null,
                s.rating?row('Рейтинг · 30 минут',Object.entries(s.rating).map(([id,ms])=>id+' · '+ms+' мс').join(', ')):null,
                s.temporary?row('Исключение · '+s.temporary,'До автоматического отзыва',timer):null,
                s.temporary?action('Отозвать сейчас',()=>confirm(null)):null,
                hint('Источник · Cloudflare. Время указано для каждого выхода. Исключение действует только для указанного IP и страны.')),
                ...s.samples.map(v=>card(row(v.exit+(d.via[v.exit]?' · через '+d.via[v.exit]:''),(v.country||'—')+' · '+v.ms+' мс',badge(s.temporary===v.exit?'Временно':reasons[v.reason]||'Допустим',v.reason?'warn':'good')),
                    row('HTTPS · '+(v.ip||'—'),'UDP · '+(v.udp||'—')+(v.checked?' · '+new Date(v.checked).toLocaleTimeString('ru-RU'):'')),
                    v.retry_tcp||v.retry_udp?hint('Повторная проверка · '+[v.retry_tcp?'HTTPS':'',v.retry_udp?'UDP':''].filter(Boolean).join(' и ')):null,
                    !s.temporary&&['country','unknown'].includes(v.reason)?action('Разрешить временно',()=>confirm(v)):null)),history(s)],buttons);
            if(s.temporary){
                const end=performance.now()+s.remaining*1000;
                function tick(){
                    if(!timer.isConnected)return;
                    const left=Math.max(0,Math.ceil((end-performance.now())/1000));
                    timer.textContent=Math.floor(left/60)+' мин '+left%60+' с';
                    if(left)setTimeout(tick,1000);else reload();
                }
                tick();
            }
        });
        reload();
    }
    function removePool(g){
        const f=editor('Удалить группу · '+groupName(g.id));
        const lists=d.rules.filter(r=>r.group===g.id);
        const target=pick(Object.fromEntries(d.groups.filter(v=>v.id!==g.id).map(v=>[v.id,groupName(v.id)])),d.probe_group);
        function draw(){
            f.show([card(title('Выходы вернутся в каталог','exits'),hint(g.members.join(', ')),
                lists.length?field('Перенести списки в группу',target,lists.map(v=>v.list).join(', ')):null)],
                [f.review(()=>({routing:{groups:[{op:'delete',id:g.id}],assignments:lists.map(r=>({list_ref:r.list,group_ref:target.value}))}}),draw)]);
        }
        draw();
    }
    function editPool(g){
        const f=editor(g?'Изменить группу · '+groupName(g.id):'Новая группа');
        const id=input('video',g?.id),name=input('Видео',g?groupName(g.id):''),ip=input('IPv4 через запятую');
        const mode=pick({select:'Ручной выбор',urltest:'Автовыбор по задержке',...failoverModes,...(!g||custom(g)?{follow:'Через общий пул',vivpn:'ViVPN · Cisco'}:{}),...(g?{}:Object.fromEntries(d.groups.filter(v=>!['follow','vivpn'].includes(v.mode)).map(v=>['copy:'+v.id,'Как в группе «'+groupName(v.id)+'»'])))},g?.path_kinds?'paths':g?.failover||g?.mode||'select');
        const autoReturn=input('','','checkbox');autoReturn.checked=!!g?.auto_return;
        const vpnOverride=input('','','checkbox');
        const vpnClients=input('IPv4 через запятую'),vpnDNS=input('10.x.x.x');
        const special=()=>['follow','vivpn'].includes(mode.value);
        const routeFields=new Map();
        let hydrated=!g?.path_kinds,dragged;
        function pathFields(id){
            if(!routeFields.has(id)){
                const via=choices.find(x=>x.id===id)?.via;
                const value=via?'hop':g?.path_kinds?.[id]||'';
                const method=pick(via?{hop:'Hop'}:{'':'Выберите способ',...pathLabels},value);
                const target=input('IPv4 выхода');
                routeFields.set(id,{method,target});
            }
            return routeFields.get(id);
        }
        const countries=input('DE, CH',g?.geo?.countries.join(', ')||'');
        const catalog=input('','','checkbox');catalog.checked=!!g?.geo?.catalog;
        const choices=exits().filter(v=>!v.transit&&(!v.group||v.group===g?.id));
        const pool=choices.map(v=>{
            const check=input('','','checkbox');check.checked=!!g&&v.group===g.id;
            return {id:v.id,check,node:el('label','ack',check,v.id+(v.via?' · через '+v.via:''))};
        });
        const manual=pick({});
        const order=box('');
        const rank=[...(g?.members||[]),...pool.map(x=>x.id).filter(id=>!g?.members.includes(id))];
        const ordered=()=>rank.filter(id=>pool.some(x=>x.id===id&&x.check.checked));
        function move(id,delta){
            const ids=ordered(),other=ids[ids.indexOf(id)+delta];
            if(!other)return;
            const i=rank.indexOf(id),j=rank.indexOf(other);
            [rank[i],rank[j]]=[rank[j],rank[i]];update();
        }
        const selected=field('Закрепить выход',manual);
        function update(){
            const old=manual.value||g?.members[0];
            const ranked=ordered();
            order.replaceChildren();
            if(mode.value==='paths'){
                order.append(hint('Отметьте готовые подключения выше. Перетащите их или используйте стрелки. При отказе Warren сначала проверит другие пути с тем же внешним IP.'));
                ranked.forEach((id,i)=>{
                    const {method,target}=pathFields(id);
                    const line=card(row((i+1)+'. '+id,i?'Резерв':'Основной путь',box('actions',
                        i?action('Выше',()=>move(id,-1)):null,i+1<ranked.length?action('Ниже',()=>move(id,1)):null)),
                        box('fields',field('Способ подключения',method),field('Внешний IPv4 VPS',target)));
                    line.draggable=true;
                    line.ondragstart=e=>{dragged=id;e.dataTransfer.setData('text/plain',id);};
                    line.ondragend=()=>{dragged=null;};
                    line.ondragover=e=>{if(dragged)e.preventDefault();};
                    line.ondrop=e=>{
                        e.preventDefault();
                        if(!dragged||dragged===id)return;
                        const index=rank.indexOf(id);
                        rank.splice(rank.indexOf(dragged),1);rank.splice(index,0,dragged);
                        dragged=null;update();
                    };
                    order.append(line);
                });
                order.append(el('label','ack',autoReturn,'Возвращаться на более приоритетный путь этого VPS'),
                    hint('Для возврата нужны две успешные проверки с интервалом от 30 секунд. При выключенном возврате рабочее подключение сохраняется.'),
                    hint('Для резерва с тем же IP выхода выберите несколько Hop с разными IPv4 входов. Адреса входов проверит Warren.'),
                    hint('Здесь используются готовые подключения из каталога. Для Reverse заранее настройте соединение на VPS.'));
            }else if(failoverModes[mode.value]){
                order.append(hint('Warren сохраняет исправный путь. При отказе проверяет его повторно вместе с резервами. Автоматического возврата нет.'));
                if(mode.value==='priority')ranked.forEach((id,i)=>order.append(row((i+1)+'. '+id,i?'Резерв':'Основной',
                    box('actions',i?action('Выше',()=>move(id,-1)):null,i+1<ranked.length?action('Ниже',()=>move(id,1)):null))));
                else order.append(hint('Рейтинг обновляется раз в 30 минут. Задержка влияет на выбор при запуске и замене.'));
            }
            const ids=pool.filter(x=>x.check.checked).map(x=>x.id);
            manual.replaceChildren(...ids.map(v=>el('option','',v)));
            if(ids.includes(old))manual.value=old;
            selected.hidden=!ids.length||!(mode.value==='select'||d.groups.some(v=>mode.value==='copy:'+v.id&&v.mode==='select'));
        }
        pool.forEach(x=>x.check.onchange=update);mode.onchange=()=>{
            update();draw();
            if(mode.value==='vivpn'){
                const fixed=d.managed_sources?.filter(x=>x.endsWith('/32'))||[];
                if(!vpnClients.value&&fixed.length===1)vpnClients.value=fixed[0].slice(0,-3);
                if(!vpnDNS.value&&api.entries)api.entries(d.sequence,'',0,'','').then(data=>{
                    if(!vpnDNS.value&&data?.vivpn_dns?.length)vpnDNS.value=data.vivpn_dns[0];
                }).catch(()=>{});
            }
        };update();
        const lists=d.rules.filter(r=>r.list&&r.action==='route'&&r.group!==g?.id).map(r=>{
            const check=input('','','checkbox');
            return {r,check,node:el('label','ack',check,r.list+' · из группы «'+groupName(r.group)+'»')};
        });
        const current=g?d.rules.filter(r=>r.list&&r.group===g.id).map(r=>r.list):[];
        function make(){
            const ids=pool.filter(x=>x.check.checked).map(x=>x.id);
            if(special()){
                if(!id.value.trim()||!name.value.trim())throw 'Укажите ID и название.';
                const group={id:id.value.trim(),name:name.value.trim(),op:g?'update':'create',mode:mode.value};
                if(mode.value==='vivpn'){
                    group.vivpn={clients:addresses(vpnClients),dns:vpnDNS.value.trim(),override_direct:vpnOverride.checked};
                    if(!group.vivpn.clients.length||!group.vivpn.dns)throw 'Укажите разрешённые адреса и DNS Cisco.';
                }
                return {routing:{groups:[group],assignments:lists.filter(x=>x.check.checked).map(x=>({list_ref:x.r.list,group_ref:group.id}))}};
            }
            if(!id.value.trim()||!name.value.trim()||!ids.length||!addresses(ip).length)throw 'Укажите ID, название, выходы и допустимые IPv4.';
            const members=ordered();
            if(!selected.hidden)members.unshift(...members.splice(members.indexOf(manual.value),1));
            const group={id:id.value.trim(),name:name.value.trim(),op:g?'update':'create',members,mode:mode.value};
            if(!hydrated)throw 'Сначала загрузите сохранённые пути группы.';
            if(mode.value==='paths'){
                if(catalog.checked)throw 'Выключите поиск свободных выходов для фиксированного набора путей.';
                const seen=new Set();
                const paths=members.map(endpoint=>{
                    const {method,target}=pathFields(endpoint),kind=method.value,ipv4=target.value.trim();
                    if(!kind||!addresses(ip).includes(ipv4))throw 'Укажите способ подключения и допустимый IPv4 для '+endpoint+'.';
                    if(kind!=='hop'&&seen.has(kind+'/'+ipv4))throw 'Для одного IPv4 выхода допустимы один Direct и один Reverse.';
                    seen.add(kind+'/'+ipv4);
                    return {endpoint,kind,ipv4};
                });
                group.path_policy={paths,auto_return:autoReturn.checked};
                group.failover='priority';group.mode='urltest';
            }else if(failoverModes[mode.value]){group.failover=mode.value;group.mode='urltest';}
            else if(g?.failover)group.failover='';
            if(g?.path_kinds&&mode.value!=='paths')group.path_policy={paths:[]};
            if(countries.value.trim()||catalog.checked||g?.geo){
                const codes=countries.value.toUpperCase().split(/[\s,]+/).filter(Boolean);
                if(catalog.checked&&(!codes.length||mode.value==='select'))throw 'Выберите автовыбор и укажите страны для поиска по каталогу.';
                group.geo={countries:codes,catalog:catalog.checked};
            }
            if(mode.value.startsWith('copy:')){delete group.mode;group.template_ref=mode.value.slice(5);}
            const change={routing:{groups:[group],assignments:lists.filter(x=>x.check.checked).map(x=>({list_ref:x.r.list,group_ref:group.id}))}};
            if(!g||custom(g))group.expected_egress_ipv4s=addresses(ip);
            else change.groups=[{group:g.id===d.probe_group?'general':'ai',allowed:addresses(ip)}];
            return change;
        }
        function draw(){
            f.show([card(title('Группа','groups'),box('fields',g?row('ID',g.id):field('ID группы',id,identityHint),field('Название группы',name))),
                special()?card(title('Выход группы','exits'),field('Выбор выхода',mode),
                    mode.value==='follow'?hint('Группа сохраняет свои списки и использует текущий выход общего пула. При отзыве доступа блокируются обе группы.'):
                    box('fields',field('Разрешённые клиенты',vpnClients,'Только управляемые IPv4, разрешённые в ViVPN.'),field('DNS Cisco',vpnDNS,'После подключения подставляется первый DNS Cisco. При смене адреса проверьте его заново.'),el('label','ack',vpnOverride,'Направлять точные домены через ViVPN даже при прямом исключении. Блокировки сохраняются.'),hint('При отключении Cisco группа будет заблокирована. Для доменов используется только DNS туннеля.'))):
                card(title('Пул выходов','exits'),...pool.map(x=>x.node),
                    !pool.length?box('alert','Сначала добавьте свободный выход в каталог.'):null,
                    field('Выбор выхода',mode,g?'':'Из образца копируются только режим и параметры проверки.'),selected,order,field('Допустимые IPv4 группы',ip,ipHint+' При смене пула удалите лишние IP.')),
                special()||g?.id===d.probe_group?null:card(title('География выходов','router'),
                    field('Разрешённые страны',countries,'Коды через запятую, например DE, CH или KZ. Пустое поле отключает фильтр.'),
                    el('label','ack',catalog,'Проверять также свободные выходы каталога'),
                    hint('Для поиска по каталогу включите автовыбор. Этот режим доступен одной группе. Для новых адресов обновите допустимые IPv4.'),
                    hint('Warren проверяет IP через HTTPS и UDP у Cloudflare. Без подтверждения страны и адреса группа закрыта. Автовыбор сохраняет рабочий выход до отказа.')),
                card(title('Перенести списки в группу','lists'),hint(current.length?'Уже назначены · '+current.join(', '):'Отметьте сервисы для нового маршрута.'),
                    ...lists.map(x=>x.node),hint('Для переноса отдельного списка в другую группу откройте «Списки».'))],
                pool.length||special()?[f.review(make,draw)]:[link('Каталог выходов','exits')]);
        }
        draw();
        if(g)f.run(async()=>{
            const data=checked(await api.entries(d.sequence,'',0,'',''));
            const values=custom(g)?data?.custom?.[g.id]:data?.[g.id===d.probe_group?'general':'ai'];
            if(g.mode==='follow'){f.message.textContent='';return;}
            if(g.mode==='vivpn'&&data.vivpn){vpnClients.value=data.vivpn.clients.join(', ');vpnDNS.value=data.vivpn.dns;vpnOverride.checked=!!data.vivpn.override_direct;f.message.textContent='';return;}
            if(!values)throw 'Не удалось получить допустимые IP.';
            if(g.path_kinds){
                const pp=data.path_policies?.[g.id];
                if(!pp||pp.paths.length!==g.members.length)throw 'Не удалось загрузить сохранённые пути.';
                pp.paths.forEach(x=>{pathFields(x.endpoint).target.value=x.ipv4;});
                hydrated=true;
            }
            ip.value=values.join(', ');f.message.textContent='';
        });
    }
    function groups(ai){
        const role=ai?'ai':'general';
        const nodes=[...new Set(Object.values(d.via))];
        const groups=d.groups.filter(g=>ai?g.id===d.priority_group:g.id===d.probe_group);
        const cards=groups.map(g=>card(box('line',title(groupName(g.id),ai?'ai':'exits'),badge(selectionName(g),'blue')),
            ...(ai?g.members:[]).map(id=>row(id,d.via[id]?'Через '+d.via[id]:'Без промежуточного узла',
                box('actions',active()&&d.selected[g.id]===id?badge('Выбран','good'):badge('В группе'),
                    changeIPAction(id),writable()?action('Заменить',()=>editExit(role,id)):null,
                    writable()&&g.members.length>1?action('Состав пула',()=>editPool(g)):null))),
            writable()?box('actions',action('Добавить выход',()=>editExit(role)),action('Настроить группу',()=>g.geo||g.failover?editPool(g):editExit(role,'',false,true))):null,
            ai&&writable()?box('actions',action('Выбрать страны',()=>editPool(g)),g.geo?action('География выходов',()=>showGeo(g)):null):null,
            hint('При отказе защищённый трафик блокируется. Имя узла не подтверждает страну выхода.')));
        if(!ai)return [card(box('line',title('Каталог выходов','exits'),badge(exits().filter(v=>!v.transit).length)),
            hint('Сохраните подключение и назначьте его группе. Чтобы удалить занятый выход, сначала освободите его.'),
            ...exits().filter(v=>!v.transit).map(v=>row(v.id,(v.group?groupName(v.group):'Свободен')+(v.via?' · через '+v.via:''),
                box('actions',v.group&&unavailable()?badge(unavailable(),'warn'):v.group&&gate(v.group)==='blocked'?badge('Заблокировано','warn'):
                    v.group&&d.selected[v.group]===v.id?badge('Выбран','good'):null,
                    changeIPAction(v.id),writable()?action('Заменить',()=>editExit(v.group===d.probe_group?'general':v.group&&v.group===d.priority_group?'ai':'catalog',v.id)):null,
                    writable()&&!v.group?action('Удалить',()=>editExit('catalog',v.id,true)):null))),
            box('actions',writable()?action('Добавить в каталог',()=>editExit('catalog')):null,link('К группам','groups'))),
            ...cards,card(title('Транзитные узлы','router'),hint('Промежуточный VPS можно указать при добавлении или замене выхода.'),
            ...nodes.map(id=>row(id,'Используют '+Object.keys(d.via).filter(key=>d.via[key]===id).join(', '),writable()?box('actions',changeIPAction(id),action('Заменить',()=>editExit('transit',id))):null))),checker()];
        if(!groups.length&&writable())cards.push(card(title('Отдельная группа','ai'),hint('Для активации понадобятся ссылка на отдельный VPS, его внешний IP и список доменов.'),action('Настроить AItools',()=>editExit('ai'))));
        const rows=d.rules.filter(r=>r.action==='route'&&r.group===d.priority_group);
        return [card(box('line',title('Приоритетный маршрут','ai'),badge(({enabled:'Разрешён',blocked:'Закрыт',unused:'Не задан'})[d.priority_gate]||'Неизвестно',d.priority_gate==='enabled'?'good':'warn')),
            hint('Приоритет выше общего пула и полного туннеля устройства. Блокировки и явные исключения проверяются раньше.')),
            ...cards,card(title('Списки AItools'),...rows.map(r=>row(r.list||r.id,kind[d.lists.find(x=>x.id===r.list)?.kind],badge(num(d.lists.find(x=>x.id===r.list)?.count||0)))),link('Все списки','lists')),
            info('Проверка выхода','Если проверка внешнего IP не прошла, Warren блокирует новые подключения и закрывает активные TCP- и UDP-сессии AItools. После успешной проверки можно подключиться заново. В разделе «География выходов» можно временно разрешить другую страну для одного проверенного IP.')];
    }
    function orderActions(rule){
        if(!['priority','normal','override'].includes(rule.phase))return null;
        const level=d.rules.filter(r=>r.phase===rule.phase).map(r=>r.id);
        const index=level.indexOf(rule.id);
        if(level.length<2)return null;
        function shift(delta){
            const order=level.slice(),other=index+delta;
            [order[index],order[other]]=[order[other],order[index]];
            const f=editor('Порядок · '+phase[rule.phase]);
            const draw=()=>f.show([card(title('Новое положение правила','rules'),
                hint('Меняется только порядок внутри уровня. Побеждает первое совпадение.'),
                ...order.map((id,i)=>row((i+1)+'. '+id,label(d.rules.find(r=>r.id===id)),id===rule.id?badge('Перемещено','blue'):null)))],
                [f.review(()=>({rule_order:order}),draw)]);
            draw();
        }
        return box('actions',index?action('Выше',()=>shift(-1)):null,index+1<level.length?action('Ниже',()=>shift(1)):null);
    }
    function catalog(rules){
        const search=el('input');search.placeholder=rules?'Поиск по правилу или списку':'Поиск по имени списка';
        search.setAttribute('aria-label',search.placeholder);
        const body=box('catalog'),counter=badge(''),filter=el('select');
        filter.setAttribute('aria-label','Назначение');
        for(const [key,val] of Object.entries({'':'Все назначения',...phase})){
            const o=el('option','',val);o.value=key;filter.append(o);
        }
        function update(){
            const src=rules?d.rules:d.lists;body.replaceChildren();
            src.forEach((v,i)=>{
                const targets=rules?[v]:d.rules.filter(r=>r.list===v.id);
                const caption=targets.map(r=>phase[r.phase]+(r.override_of?' из '+r.override_of:'')+' → '+label(r)).join(' · ');
                if(filter.value&&!targets.some(r=>r.phase===filter.value))return;
                if(![v.id,v.list||'',caption].join(' ').toLowerCase().includes(search.value.trim().toLowerCase()))return;
                body.append(row((rules?(i+1)+'. ':'')+v.id,rules?(v.list||'Без списка')+' · '+phase[v.phase]:kind[v.kind]+' · '+(caption||'Без правила'),
                    box('actions',badge(rules?label(v):num(v.count),rules&&v.phase==='priority'?'violet':'blue'),
                        rules&&writable()?orderActions(v):null,
                        !rules&&writable()?action(feedOf(v.id)?'Открыть':'Изменить',()=>editList(v)):null)));
            });
            counter.textContent=body.childElementCount+' из '+src.length;
            if(!body.childElementCount)body.append(hint('Совпадений нет.'));
        }
        search.oninput=filter.onchange=update;update();
        return [...(rules?[]:[subscriptions()]),card(box('line',title(rules?'Порядок обработки':'Состав профиля',page),counter),
            hint(rules?'Первое совпадение определяет маршрут. Блокировки и прямые исключения всегда выше личных выборок. Порядок меняется внутри уровня.':'Количество записей после нормализации. Редактор загружает записи частями.'),
            box('filters',search,filter),body,
            writable()?(rules?action('Изменить режим клиента',switchMode):action('Создать список',()=>editList())):null),checker()];
    }
    function setup(){
        const screens=['Проверка платы','Клиент и выходы','Правила','Первый запуск'];
        const steps=box('steps',...screens.map((x,i)=>btn((i+1)+' · '+x,()=>{step=i;render();},i===step?'chosen':'')));
        let content;
        if(step===0)content=card(title('Подготовка OpenWrt','router'),hint('Установщик проверяет плату, раздел, пакеты и профиль до открытия мастера.'),
            row('Warren',d.core,badge('Установлен','good')),row('Движок',d.engine,badge('В комплекте')),row('WAN','Состояние интерфейса',state(d.observation_valid?d.wan_up:null)),row('fw4','Системный firewall',state(d.observation_valid?d.fw4_present:null)));
        if(step===1)content=card(title('Область действия','users'),...d.managed_sources.map(x=>row(x,d.interfaces.join(', '),badge('IPv4'))),...d.groups.map(g=>row(groupName(g.id),g.members.join(', '),badge(g.mode))),
            hint('Для всего входного интерфейса блокируется транзитный IPv6. Локальный доступ сохраняется.'));
        if(step===2)content=box('stack',card(title('План №'+d.plan_revision,'rules'),row('Списки','Записей · '+num(d.lists.reduce((s,x)=>s+x.count,0)),badge(d.lists.length)),row('Правила','По умолчанию напрямую',badge(d.rules.length))),checker());
        if(step===3){
            if(d.setup && api.start && !d.plan_error && d.observation_valid && d.wan_up && d.fw4_present && !d.pending){
                const confirm=el('input');confirm.type='checkbox';
                const start=btn('Включить и проверить',()=>refresh(true),'primary','shield');
                start.disabled=true;confirm.onchange=()=>{start.disabled=!confirm.checked;};
                content=card(title('Включение защиты'),hint('Warren включит перехват, проверит выход и настроит автозапуск. При ошибке проверки доступ клиента в интернет может быть временно закрыт. Сохраните доступ по LAN.'),
                    el('label','ack',confirm,'Проверил клиента, ограничения IPv6 и выходы.'),start);
            }else content=card(title('Первый запуск'),hint(d.enabled?'Профиль уже включён. Повторный запуск недоступен.':'Проверьте WAN, firewall, профиль и права записи. Первый запуск доступен до первой успешной активации.'),link('К диагностике','health'));
        }
        return [steps,content,box('line',step?btn('Назад',()=>{step--;render();},'secondary'):null,step<3?btn('Дальше',()=>{step++;render();},'primary','arrow'):null)];
    }
    let serviceTimer;
    const awgModes={local:'Только локальный доступ',split:'Общий сплит',general:'Остальное через общий пул',listed:'Только по спискам'};
    const verbs={'awg-queues-on':'Включить очереди','awg-queues-off':'Вернуть лимиты nft','awg-route':'Маршрутизация','awg-install':'Установить AWG','awg-create':'Добавить клиента AWG','awg-revoke':'Отозвать доступ','vpn-prepare':'Подготовить Cisco', 'vpn-auto-on':'Включить автовход','vpn-auto-off':'Выключить автовход',
            'vpn-install':'Установить ViVPN',prepare:'Подготовить пару',publish:'Установить службы',check:'Проверить пути',activate:'Подключить к общему пулу',verify:'Проверить маршрут',health:'Проверить службы',pause:'Приостановить',resume:'Возобновить',recover:'Восстановить',rotate:'Сменить ключи и SNI',finalize:'Завершить замену',rollback:'Вернуть профиль',revoke:'Экстренно отозвать',remove:'Удалить службы',forget:'Забыть запись',qos:'Изменить профиль QoS','vpn-up':'Подключить ViVPN','vpn-down':'Отключить ViVPN','remote-start':'Открыть удалённый доступ','remote-stop':'Закрыть удалённый доступ',poll:'Запросить обновления','bot-restart':'Перезапустить бота'};
    const phaseNames={prepared:'План готов',published:'Установлено',verified:'Проверено',active:'Активна',paused:'Приостановлена',restored:'Профиль возвращён',revoked:'Отозвана',removed:'Удалена',removing:'Очистка',retiring:'Отзыв старой версии',revoking:'Идёт отзыв',finalizing:'Замена',activating:'Подключение',restoring:'Откат',sender:'Отправитель',receiver:'Приёмник',recovering:'Восстановление',pausing:'Остановка',resuming:'Запуск'};
    const qosNames={off:'Без профиля',standard:'Обычный',priority:'Высокий приоритет',bulk:'Фоновый',limit_1mbit:'Лимит 1 Мбит/с',limit_10mbit:'Лимит 10 Мбит/с'};
    function vpnAccount(){
        clearTimeout(serviceTimer);
        const f=editor('Настройка ViVPN');
        const user=input('Логин'),pass=input('Пароль','','password'),seed=input('Секрет TOTP','','password');
        [user,pass,seed].forEach(v=>{v.autocomplete='off';v.spellcheck=false;});
        const submit=btn('Сохранить на роутере',()=>f.run(async()=>{
            if(!user.value.trim()||!pass.value||!seed.value.trim())throw 'Заполните все поля.';
            const payload=JSON.stringify({username:user.value.trim(),password:pass.value,seed:seed.value.trim()});
            user.value=pass.value=seed.value='';
            const r=await api.vpnCredentials(payload);
            if(!r?.saved)throw 'Не удалось сохранить. Проверьте данные и секрет TOTP в формате Base32.';
            await refresh();
        }),'primary');
        f.show([card(title('Учётная запись Cisco','shield'),hint('Сохранение заменит все данные входа. Они хранятся в закрытом файле на роутере и доступны root. Вход запускается отдельно.'),
            field('Пользователь',user),field('Пароль Cisco',pass),field('Секрет TOTP',seed,'Base32 из настройки аутентификатора. Одноразовый код сюда вводить не нужно.'))],[submit]);
    }
    const deviceAt=source=>(d.devices||[]).find(v=>v.source===source);
    const deviceSummary=v=>!v?'Исходный профиль':v.mode==='reset'?'Вернуть исходный профиль':
        [v.mode==='home'?'Как домашний Wi-Fi':(v.groups||[]).map(groupName).join(', ')||'Без публичных групп',v.exclude?'Exclude':'',v.vivpn?'ViVPN':''].filter(Boolean).join(' · ');
    function deviceEffects(v){
        if(v.mode==='reset')return hint('Вернутся исходные правила профиля, включая его права ViVPN и прямые исключения.');
        const home=v.mode==='home',enabled=id=>home||v.groups.includes(id);
        const general=enabled(d.probe_group);
        const rest=home?d.rules.some(r=>r.phase==='device')&&!v.peer?'Общий пул':'Напрямую':general?'Общий пул':'Блокировка';
        return box('stack',row('Остальной интернет',rest),row('Exclude',v.exclude?'Прямой выход через WAN':'Прямые исключения пропускаются'),
            d.priority_group?row('AItools',enabled(d.priority_group)?'Свой выход и фильтр стран':rest):null,
            d.priority_group&&!enabled(d.priority_group)&&general?box('alert','AI-сервисы попадут в общий пул без фильтра стран AItools, если нет более приоритетного правила.'):null,
            row('Корпоративные ресурсы',v.vivpn?'Только через ViVPN':'Заблокированы'),
            hint('Блокировки обязательны. Если выбранная группа недоступна, другое направление не подставляется.'));
    }
    function deviceEdit(source,peer='',name='',orphan=false){
        clearTimeout(serviceTimer);
        const old=deviceAt(source),f=editor('Права устройства');
        const mode=pick({home:'Как домашний Wi-Fi',custom:'Выбрать группы',...(old?{reset:'Вернуть исходный профиль'}:{})},orphan?'reset':old?.mode||'home');
        mode.disabled=orphan;
        const toggler=on=>{const x=input('','','checkbox');x.checked=!!on;return x;};
        const groups=d.groups.filter(g=>g.mode!=='vivpn').map(g=>[g,toggler(old?.groups?.includes(g.id))]);
        const vpn=d.groups.find(g=>g.mode==='vivpn');
        const exclude=toggler(old?.exclude??true),vpnOn=toggler(old?old.vivpn:!peer&&vpn?.client_allowed);
        vpnOn.disabled=!vpn||!peer&&!vpn.client_allowed;
        const make=()=>{
            const v={source,mode:mode.value};
            if(peer)v.peer=peer;
            if(v.mode!=='reset'){
                v.groups=v.mode==='custom'?groups.filter(([,x])=>x.checked).map(([g])=>g.id):[];
                v.exclude=exclude.checked;
                if(vpnOn.checked&&!vpnOn.disabled)v.vivpn=vpn.id;
            }
            return {device:v};
        };
        const toggle=(x,label)=>el('label','ack',x,label);
        function draw(){
            const details=box('stack',deviceEffects(make().device));
            for(const x of [exclude,vpnOn,...groups.map(([,x])=>x)])x.onchange=()=>details.replaceChildren(deviceEffects(make().device));
            const reset=mode.value==='reset';
            f.show([card(title(name||source,'users'),hint(peer?'AWG · '+source:d.interfaces.join(', ')+' · '+source),field('Интернет',mode),
                ...(mode.value==='custom'?groups.map(([g,x])=>toggle(x,g.id===d.probe_group?'Общий пул · весь остальной интернет':groupName(g.id))):[]),
                !reset?toggle(exclude,'Exclude · прямые исключения'):null),
                !reset?card(title('Дополнительный доступ','shield'),toggle(vpnOn,'ViVPN · корпоративная сеть'),
                    vpnOn.disabled?hint(vpn?'Сначала разрешите устройство в корпоративной группе.':'Сначала настройте корпоративную группу ViVPN.'):null,
                    row('Ресурсы соседних роутеров','',badge('Недоступно')),row('Rainy Day','',badge('Недоступно'))):null,
                card(title('Куда пойдёт трафик','rules'),details,hint('При применении профиля Mihomo перезапустится для всех клиентов. Ключи и QoS сохранятся.'),peer?hint('Прямые запреты IPv4 продолжают действовать. Новые права заменят прежний выбор маршрута до сброса.'):null)],
                [f.review(make,draw)]);
        }
        mode.onchange=()=>{
            if(!old){exclude.checked=mode.value==='home';vpnOn.checked=mode.value==='home'&&!peer&&!!vpn?.client_allowed;}
            draw();
        };draw();
    }
    function serviceEdit(op,args={},plan){
        clearTimeout(serviceTimer);
        const f=editor(verbs[op]);
        const port=input('Начальный порт',String((plan?.port||38555)+5),'number');
        const pathOrder=pick({reverse:'Только Reverse','direct,reverse':'VLESS Direct → Reverse','reverse,direct':'Reverse → VLESS Direct','hop,reverse':'Hop → Reverse','reverse,hop':'Reverse → Hop','direct,reverse,hop':'VLESS Direct → Reverse → Hop','direct,hop,reverse':'VLESS Direct → Hop → Reverse','reverse,direct,hop':'Reverse → VLESS Direct → Hop','reverse,hop,direct':'Reverse → Hop → VLESS Direct','hop,reverse,direct':'Hop → Reverse → VLESS Direct','hop,direct,reverse':'Hop → VLESS Direct → Reverse'});
        const direct=pick(Object.fromEntries(exits().filter(v=>!v.transit&&!v.via&&!d.via[v.id]&&(!v.group||v.group===d.probe_group)).map(v=>[v.id,v.id])));
        const auto=input('','','checkbox');
        const sni=input('origin.warren.test',plan?.sni||'origin.warren.test');
        const client=input('Имя клиента'),resource=input('IPv4 устройства в LAN');
        const profile=pick(qosNames,args.profile);const {profile:old,policy,splitReady,...base}=args;
        const route=pick(awgModes,policy?.route||'local');
        const exceptions=[];
        const addRule=(r={})=>exceptions.push({network:input('IPv4/маска',r.network||''),mode:pick({block:'Запретить',split:awgModes.split,general:awgModes.general,listed:awgModes.listed},r.mode||'block')});
        for(const r of policy?.rules||[])addRule(r);
        const effects={
            prepare:'Проверит два VPS по SSH и создаст закрытый план на роутере. Для постоянного Reverse нужны пять свободных портов.',
            rotate:'Создаст параллельную версию с новыми ключами. Прежняя продолжит работу до отдельного подтверждения замены.',
            publish:'Установит отдельные службы на обоих VPS с автозапуском. Маршруты пока сохранятся.',
            activate:'Проверит адрес выхода и применит маршруты. Общий процесс Mihomo перезапустится. Соединения могут прерваться.',
            finalize:'Старая версия будет удалена на обоих VPS. Вернуть её ключи через откат будет нельзя.',
            revoke:'Сначала закроет общий пул, включая Direct, затем удалит службы этой версии на обоих VPS. Для восстановления выполните «Вернуть профиль».',
            remove:'Удалит только службы этой операции. Запись останется на роутере.',
            forget:'Удалит локальную запись и ключи этой версии. Доступ к самому серверу сохранится.',
            rollback:'Вернёт предыдущее подключение и перезапустит Mihomo. Службы останутся до удаления.',
            pause:'Остановит выделенные службы и автозапуск. Зависящие от них пути станут недоступны.',
            'remote-start':'Откроет туннель SSH и LuCI к ранее настроенному узлу Remote Admin. Используйте только доверенный сервер.',
            'remote-stop':'Закроет действующий туннель Remote Admin. Удалённая сессия может прерваться.',
            poll:'Агент Remote Admin выполнит один опрос по своей конфигурации.',
            'awg-queues-on':'Установит недостающие пакеты tc-full, kmod-sched-core и kmod-ifb из OpenWrt. Для каждого клиента с лимитом 1 или 10 Мбит/с создаст отдельную очередь HTB с FQ-CoDel в обоих направлениях. При сбое Warren вернёт лимиты nft.',
            'awg-queues-off':'Сначала восстановит ограничения nft, затем уберёт очереди Warren и IFB. Профили клиентов и установленные пакеты сохранятся.',
            'awg-install':'Установит проверенные пакеты AWG и QR, запустит awg0 с автозапуском и добавит отдельные правила AWG. Адрес туннеля 172.27.86.1/24, UDP 51871. Вход с WAN не открывается.',
            'awg-create':'Ключ выдаётся один раз. Локальный профиль не меняет интернет. Для сплита профиль направит весь трафик и DNS в туннель. IPv6 в туннеле блокируется.',
            'awg-route':'Правила действуют на новые соединения. Смена маршрута не меняет ключ или QoS. Переподключите клиент после изменения.',
            'awg-revoke':'Ключ немедленно перестанет работать. Адрес клиента и его профиль QoS будут освобождены.',
            qos:'Применит профиль только к выбранному клиенту AWG и сохранит остальные ограничения.',
            'vpn-install':'Установит модуль из проверенной сборки Warren. При наличии локального комплекта автоматически подготовит Cisco Secure Client и зависимости. Установка не выполняет вход.',
            'vpn-prepare':'Проверит локальные пакеты, установит зависимости и запустит службу Cisco без авторизации. Требуется 2 ГБ свободного места.',
            'vpn-auto-on':'При загрузке роутера Warren один раз подключит Cisco, когда будут готовы время, WAN и правила группы ViVPN. Вход может завершить другую сессию. Ручное отключение действует до перезагрузки.',
            'vpn-auto-off':'Следующая загрузка пройдёт без входа в Cisco. Текущее подключение сохранится.',
            'vpn-up':'Одна попытка входа через установленный модуль, без повторной отправки кода.',
            'vpn-down':'Корпоративный туннель будет отключён. Действующие соединения могут прерваться.'
        };
        function draw(){
            const inputs=[];
            if(['prepare','rotate'].includes(op))inputs.push(field('Начальный порт',port,'Пять последовательных TCP-портов'));
            if(op==='prepare'){
                inputs.push(field('Порядок путей',pathOrder));
                pathOrder.onchange=draw;
                if(pathOrder.value.includes('direct'))inputs.push(field('Прямой VLESS',direct,'Нужен выход без моста с адресом конечного VPS.'));
                if(pathOrder.value.includes(','))inputs.push(el('label','ack',auto,'Автовозврат на приоритетный путь'));
            }
            if(op==='rotate')inputs.push(field('Новое имя SNI',sni,'Оставьте текущее имя для смены только ключей.'));
            if(op==='awg-create')inputs.push(field('Имя клиента',client,'До 32 символов латиницей, цифры, точка, дефис и подчёркивание.'),field('IPv4 устройства в LAN',resource,'Необязательно. Клиент получит доступ ко всем портам одного устройства. Используйте закреплённый адрес.'));
            if(op==='awg-create'||op==='awg-route'){
                route.onchange=draw;
                inputs.push(field('Маршрутизация',route));
                if(route.value!=='local'){
                    inputs.push(hint('Сначала действуют правила Warren, включая исключения, блокировки и AItools. Если совпадений нет, общий сплит идёт напрямую, общий пул использует general, а «Только по спискам» запрещает соединение.'),
                        hint('Исключения для прямых обращений к публичным IPv4. До 8 непересекающихся сетей. Для одного IP укажите /32. Запрет срабатывает до сплита. Домены с FakeIP обрабатываются по общим спискам.'));
                    exceptions.forEach((r,i)=>inputs.push(box('stack',field('Сеть '+(i+1),r.network),field('Действие',r.mode),action('Убрать сеть',()=>{exceptions.splice(i,1);draw()}))));
                    if(exceptions.length<8)inputs.push(action('Добавить сеть',()=>{addRule();draw()}));
                }
                if(op==='awg-route'&&(route.value==='local')!==(policy.route==='local'))inputs.push(hint(route.value==='local'?'Удалите DNS туннеля и оставьте в AllowedIPs только 172.27.86.1/32 и выданный ресурс. Исключения будут удалены.':'Обновите профиль на устройстве. Задайте DNS = 172.27.86.1 и AllowedIPs = 0.0.0.0/0, ::/0.'));
            }
            if(op==='qos')inputs.push(field('Профиль',profile));
            const target=args.pair||args.client||'Этот роутер';
            f.show([card(title(target,'router'),hint(effects[op]||'Выполнится одно действие. Результат сохранится на роутере.'),...inputs)],[action('Проверить план',()=>f.run(async()=>{
                const a={...base,action:op,sequence:d.sequence};
                if(['prepare','rotate'].includes(op))a.port=Number(port.value);
                if(op==='prepare'){
                    a.paths={order:pathOrder.value.split(','),auto_return:pathOrder.value.includes(',')&&auto.checked};
                    if(a.paths.order.includes('direct')){
                        if(!direct.value)throw 'Сначала добавьте прямой VLESS в каталог.';
                        a.paths.direct_id=direct.value;
                    }
                }
                if(op==='rotate')a.sni=sni.value.trim();
                if(op==='awg-create'){
                    if(location.protocol!=='https:'&&!api.preview)throw 'Откройте LuCI по HTTPS для выдачи ключа.';
                    a.client=client.value.trim();
                    if(!/^[a-zA-Z0-9_.-]{1,32}$/.test(a.client)||['.','..'].includes(a.client))throw 'Проверьте имя клиента.';
                    if(resource.value.trim())a.resource=resource.value.trim();
                }
                if(op==='awg-create'||op==='awg-route'){
                    a.route=route.value;
                    if(a.route!=='local'&&splitReady===false)throw 'Сплит AWG пока недоступен. Проверьте запуск Mihomo и обновите страницу.';
                    if(a.route!=='local'&&exceptions.length){
                        a.rules=exceptions.map(x=>({network:x.network.value.trim(),mode:x.mode.value}));
                        if(a.rules.some(x=>!x.network||x.mode===a.route))throw 'Укажите сеть и действие, отличное от основного.';
                    }
                }
                if(op==='qos')a.profile=profile.value;
                const payload=JSON.stringify(a),r=checked(await api.servicePlan(payload));
                if(!r?.token)throw r?.error||'Проверьте параметры и состояние служб.';
                const commit=btn('Подтвердить действие',()=>f.run(async()=>{
                    commit.disabled=true;
                    const result=checked(await api.serviceRun(payload,r.token));
                    if(op==='awg-create'){
                        if(!result?.profile||!result.qr)throw result?.error||'Профиль не получен. Проверьте список клиентов перед повтором.';
                        const img=el('img','awg-qr');
                        img.alt='QR для подключения клиента '+a.client;
                        img.src='data:image/svg+xml;base64,'+result.qr;
                        const download=btn('Скачать .conf',()=>{
                            const link=el('a');link.download=a.client+'.conf';
                            link.href=URL.createObjectURL(new Blob([result.profile],{type:'text/plain'}));
                            link.click();setTimeout(()=>URL.revokeObjectURL(link.href),3000);
                        },'primary');
                        f.show([card(title('Клиент добавлен · '+a.client,'shield'),hint('Отсканируйте QR или сохраните файл сейчас. После закрытия страницы ключ нельзя получить заново. При потере отзовите доступ и создайте новый профиль.'),img)],[download,action('Готово',()=>refresh())]);
                        return;
                    }
                    if(!result?.job)throw result?.error||'Нет подтверждения запуска. Обновите состояние.';
                    await refresh();
                }),'primary');
                f.show([card(title('Подтверждение','shield'),row(target,plan?.operation_id?.slice(0,12),badge(verbs[op],'blue')),
                    op==='awg-create'?row('Клиент',a.client,badge(a.resource||'Без устройства LAN')):null,
                    a.route?row('Маршрутизация',awgModes[a.route]):null,
                    ...(a.rules||[]).map(x=>row(x.network,awgModes[x.mode]||'Запретить')),
                    a.port?row('Порты',a.sni,badge(a.port+'–'+(a.port+4))):null,
                    a.paths?row('Приоритет',a.paths.order.map(v=>pathLabels[v]).join(' → '),badge(a.paths.auto_return?'Автовозврат':'Удерживать')):null,
                    a.profile?row('Новый профиль','',badge(qosNames[a.profile])):null,
                    hint(effects[op]||'Проверьте выбор перед запуском.'),op==='awg-create'?hint('Дождитесь QR и сохраните профиль.'):hint('После запуска вкладку можно закрыть. Результат будет в разделе «VPS и службы».'))],[commit,action('Назад',draw)]);
            }))]);
        }
        draw();
    }
    function services(){
        const area=box('stack',hint('Загружаю состояние служб…'));
        let polling=false;
        const status={running:'Выполняется',done:'Завершено',failed:'Нужна проверка',interrupted:'Прервано'};
        const load=async()=>{
            try{
                const s=await api.services();
                if(!area.isConnected)return;
                if(!s?.modules)throw Error();
                const t=s.task,m=s.modules,working=t?.result==='running';
                if(polling&&!working){await refresh();return;}
                polling=working;
                const write=api.servicePlan&&api.serviceRun&&!working;
                const act=(op,args,plan)=>write?action(verbs[op],()=>serviceEdit(op,args,plan)):null;
                const blocks=[];
                if(t){
                    const h=t.report?.health;
                    blocks.push(card(box('line',title('Последняя операция','clock'),badge(status[t.result],working?'blue':t.result==='done'?'good':'warn')),
                        row(verbs[t.request.action],(t.request.pair||'Роутер')+' · '+t.job.slice(0,12),text(new Date(t.started*1000).toLocaleTimeString('ru-RU'),'small')),
                        h?hint('Вход · '+h.entry.state+'   Выход · '+h.exit.state+(h.reverse_connected==null?'':h.reverse_connected?'   Reverse подключён':'   Нет регистрации Reverse')):null,
                        t.error?hint(t.error):null,working?hint('Можно закрыть вкладку. Статус обновляется автоматически.'):null));
                }
                if(page==='services'){
                    if(!s.pairs?.length)blocks.push(card(title('Пары VPS','router'),hint('Нет привязанных пар. Для подключения подготовьте SSH-доступ и проверьте ключи обоих узлов на роутере.'),link('Готовые выходы','exits')));
                    for(const p of s.pairs||[]){
                        blocks.push(card(box('line',title(p.name,'router'),!p.invalid?act('prepare',{pair:p.name}):null),p.invalid?hint('Пара занята или привязка недоступна. Обновите состояние.'):hint('Каждая версия имеет собственные ключи и порты.')));
                        for(const v of p.plans||[]){
                            const args={pair:p.name,id:v.operation_id};
                            const ops=v.state==='active'&&!v.current?[]:({prepared:['publish','remove'],receiver:['publish','remove'],sender:['publish','remove'],published:['check','remove'],verified:['check','activate','remove'],active:['verify',...(v.parent&&!v.sealed?['finalize']:['rotate']),...(v.paths?.direct_id?[]:['pause']),'rollback',...(v.reverse_endpoint?['revoke']:[])],paused:['resume','rollback','revoke'],removed:['forget'],revoking:['revoke'],revoked:[v.activated?'rollback':'remove'],restored:['remove'],removing:['remove'],finalizing:['finalize'],activating:['activate','rollback'],pausing:['pause'],resuming:['resume'],restoring:['rollback'],recovering:['recover']})[v.state]||[];
                            if(v.persistent&&['active','published','verified','paused'].includes(v.state))ops.unshift('health');
                            if(v.persistent&&(v.current||['published','verified'].includes(v.state)))ops.push('recover');
                            const owner=g=>g.members.some(k=>k===v.endpoint||k===v.reverse_endpoint);
                            const main=d.groups.some(g=>g.id===d.probe_group&&owner(g));
                            const refs=d.groups.filter(g=>owner(g)||main&&g.mode==='follow').map(g=>groupName(g.id));
                            blocks.push(card(box('line',title(v.entry_node_id+' → '+v.exit_node_id,'exits'),badge(v.state==='active'&&!v.current?'Другая ревизия':phaseNames[v.state]||v.state,v.current?'good':'blue')),
                                row(v.sni||'Встроенный TLS',v.operation_id.slice(0,12)+' · TCP '+v.port,badge(v.country||'—')),
                                hint((v.paths?.order||[v.reverse_endpoint?'hop + reverse':'hop']).map(x=>pathLabels[x]||x).join(' → ')),
                                refs.length?hint('Зависимые группы · '+refs.join(', ')):null,
                                v.parent?hint('Предыдущая версия · '+v.parent.slice(0,12)+(v.sealed?' · отозвана':'')):null,
                                ['removing','revoking','retiring'].includes(v.state)?hint('Вход · '+(v.entry_removed?'удалён':'нет подтверждения')+'   Выход · '+(v.exit_removed?'удалён':'нет подтверждения')):null,
                                box('actions',...ops.map(op=>act(op,args,v)))));
                        }
                    }
                    const mod=(name,available,button)=>row(name,button,badge(available?'Установлен':'Не установлен',available?'blue':''));
                    blocks.push(card(title('Модули роутера','system'),
                        row('ViVPN',m.vivpn==='absent'?act('vpn-install'):m.vivpn==='up'?act('vpn-down'):m.vivpn==='down'&&m.seed?act('vpn-up'):null,badge(({up:'Подключён',down:'Отключён',absent:'Не установлен'})[m.vivpn]||'Неизвестно',m.vivpn==='up'?'good':'')),
                        m.plugin&&(m.autostart||m.boot_supported&&m.seed)?row('Автовход ViVPN при загрузке',m.autostart?'Включён · одна попытка':'Выключен',act(m.autostart?'vpn-auto-off':'vpn-auto-on')):null,
                        m.plugin&&m.media&&!m.backend?row('Локальные пакеты Cisco','Нужна подготовка',act('vpn-prepare')):null,
                        m.plugin?row('Cisco Secure Client',m.backend?(m.seed?'Данные сохранены':'Требуется настройка'):'Ожидание локальной службы Cisco',write&&api.vpnCredentials?action('Настроить ViVPN',vpnAccount):null):null,
                        mod('Remote Admin',m.remote,m.remote?box('actions',act('poll'),m.tunnel==='up'?act('remote-stop'):m.tunnel==='down'?act('remote-start'):null):null),mod('Telegram',m.telegram,m.telegram?act('bot-restart'):null),link('Клиенты AWG и QoS','users')));
                }else{
                    blocks.push(card(title('AmneziaWG и QoS','users'),hint(m.awg==='ready'?'Клиенты awg0 · '+m.peers.length+(m.recent_peers==null?'':' · За последние 3 минуты подключались '+m.recent_peers):m.awg==='absent'?'Интерфейс awg0 отсутствует.':'Проверьте настройки awg0 и привязки адресов.'),
                        m.awg_installable?row('Сервер AWG','Для этой версии OpenWrt доступны пакеты',act('awg-install')):null,
                        m.awg==='absent'&&!m.awg_installable?hint('Проверьте версию ядра и отсутствие других настроек AWG, QoS или занятой подсети.'):null,
                        m.awg_managed&&m.awg==='ready'?row('Вход из LAN',m.awg_endpoint+':51871 · UDP',act('awg-create',{splitReady:m.awg_split_ready})):null,
                        m.awg_managed&&m.awg==='ready'&&m.queue_state?row('Ограничение скорости',({
                            off:'Лимиты nft · превышение скорости приводит к потере пакетов',
                            idle:'Очереди включены · выберите клиенту лимит 1 или 10 Мбит/с',
                            active:'HTB + FQ-CoDel · отдельные очереди на приём и отдачу',
                            fallback:'Работают резервные лимиты nft. Warren проверяет очереди каждые 5 секунд.',
                            conflict:'Не удалось проверить очереди. Проверьте пакеты и настройки tc на awg0.'
                        })[m.queue_state],m.awg_firewall_ready?act(m.queues_enabled?'awg-queues-off':'awg-queues-on'):null):null,
                        m.awg_firewall_ready===false?hint('Не найдены цепочки firewall для AWG. DNS, маршрутизация и QoS клиентов могут не работать. Обновите состояние после запуска firewall.'):
                        m.awg_split_ready===false?hint('Входы сплита недоступны. Проверьте работу движка Warren. Для новых клиентов доступен только локальный режим.'):null,
                        ...(m.peers||[]).map(x=>box('stack',row(x.name+' · '+x.address,m.awg_managed?(Object.hasOwn(m.resources||{},x.name)?m.resources[x.name]:'Без устройства LAN'):'Клиент OpenWrt',badge(qosNames[x.profile])),
                            m.awg_routes?.[x.name]?.route==='local'?hint('Для доступа к группам сначала включите сплит в маршрутизации и обновите профиль на устройстве.'):null,
                            m.awg_managed?hint(m.awg_handshakes?.[x.name]>0?'Последнее рукопожатие · '+new Date(m.awg_handshakes[x.name]*1000).toLocaleString('ru-RU'):'Рукопожатий с момента запуска нет'):null,
                            deviceAt(x.address)?hint(deviceSummary(deviceAt(x.address))):m.awg_routes?.[x.name]?hint(awgModes[m.awg_routes[x.name].route]+' · Сетевых исключений: '+m.awg_routes[x.name].rules.length):null,
                            box('actions',writable()&&!working&&m.awg_routes?.[x.name]?.peer&&m.awg_routes[x.name].route!=='local'?action('Права устройства',()=>deviceEdit(x.address,m.awg_routes[x.name].peer,x.name)):null,
                                !deviceAt(x.address)&&m.awg_routes?.[x.name]?act('awg-route',{client:x.name,policy:m.awg_routes[x.name],splitReady:m.awg_split_ready}):null,m.qos?act('qos',{client:x.name,profile:x.profile}):null,m.awg_managed?act('awg-revoke',{client:x.name}):null))),
                        ...(m.awg==='ready'&&m.awg_managed&&writable()?(d.devices||[]).filter(v=>v.peer&&!m.peers.some(p=>p.address===v.source&&m.awg_routes?.[p.name]?.peer===v.peer)).map(v=>row('Ключ отозван',v.source,action('Снять права',()=>deviceEdit(v.source,v.peer,'',true)))):[]),
                        link('VPS и службы','services')));
                }
                area.replaceChildren(...blocks);
                if(working)serviceTimer=setTimeout(load,2500);
            }catch{area.replaceChildren(info('Нет данных','Проверьте доступ к API служб и обновите состояние.'));}
        };
        if(api.services)queueMicrotask(load);else area.replaceChildren(hint('API служб недоступен.'));
        return area;
    }
    function backupSummary(b){
        const u=b.usage||{};
        return [row('Последняя полная копия',b.success?when(b.success):'Нет подтверждённой версии'),
            row(b.local?'На роутере':'На NAS при последней записи',(u.count||0)+' верс. · '+((u.bytes||0)/1048576).toFixed(2)+' МиБ'),
            b.stale?box('alert',b.success?'Больше 48 часов без полной копии.':'Создайте и проверьте первую полную копию.'):null,
            u.warning?box('alert',u.warning):null];
    }
    function backupPage(){
        const f=editor('Копии и восстановление');
        const host=input('IPv4 NAS в домашней сети'),folder=input('Имя общей папки'),user=input('Пользователь NAS');
        const password=input('Пароль NAS','','password'),key=input('Ключ восстановления','','password');
        const invited=input('','','checkbox'),client=input('second-home'),address=input('Имя московского входа или IPv4'),port=input('Новый порт','','number'),source=input('Необязательно');
        const ip=input('Новый IPv4'),pub=input('ssh-ed25519 …'),pin=input('SHA256:…');
        let data={},pairs=[],names=[],selected='',pairID='',editing=d.fresh,jobID='',local=true;
        const close=action('К мастеру',render);
        const buttons=a=>d.fresh?[...a,close]:a;
        function share(){
            if(local){
                if(!/^[-_a-zA-Z0-9]{43}$/.test(key.value.trim()))throw 'Нужен ключ восстановления из 43 символов.';
                return {local:true,key:key.value.trim()};
            }
            const cfg={host:host.value.trim(),folder:folder.value.trim(),user:user.value.trim(),password:password.value,key:key.value.trim()};
            if(cfg.password.includes(','))throw 'Для SMB используйте пароль без запятой.';
            if(!cfg.host||!cfg.folder||!cfg.user||!cfg.password||!/^[-_a-zA-Z0-9]{43}$/.test(cfg.key))throw 'Заполните параметры SMB и введите сохранённый ключ из 43 символов.';
            return cfg;
        }
        const upload=input('','','file');upload.accept='.wrb';
        const hashFile=async file=>Array.from(new Uint8Array(await crypto.subtle.digest('SHA-256',await file.arrayBuffer())),b=>b.toString(16).padStart(2,'0')).join('');
        const labels={policy:'Сохранить расписание и хранение',import:'Загрузить и проверить',export:'Скачать комплект',update:'Копия перед обновлением',invite:'Выдать приглашение', 'publish-client':'Обновить каталог клиента','check-client':'Проверить адрес и права',configure:'Проверить и сохранить',list:'Найти копии',save:'Создать копию',restore:'Восстановить на чистом роутере',verify:'Проверить копию',
            'install-cifs':'Установить поддержку SMB',client:'Создать VLESS',retry:'Продолжить создание',revoke:'Отозвать доступ',link:'Показать ссылку',preflight:'Проверить новый VPS',replace:'Восстановить VPS'};
        function command(op,make=()=>({})){
            return action(labels[op],()=>f.run(async()=>{
                const request={backup:op,...make()};
                const chosen=upload.files?.[0];
                if(op==='import'){
                    if(!chosen||!chosen.size||chosen.size>256*1048576)throw 'Выберите комплект Warren .wrb до 256 МиБ.';
                    request.hash=await hashFile(chosen);
                }
                const payload=JSON.stringify(request),plan=checked(await api.servicePlan(payload));
                if(!plan?.token)throw plan?.error||'Не удалось проверить параметры.';
                const confirm=btn('Подтвердить',()=>f.run(async()=>{
                    confirm.disabled=true;
                    if(op==='import'){
                        f.message.textContent='Загружаю зашифрованный комплект…';
                        try{await api.uploadBackup(chosen);}catch(e){confirm.disabled=false;throw e;}
                    }
                    const res=checked(await api.serviceRun(payload,plan.token));
                    if(res?.invitation){
                        const value=area('',res.invitation);value.readOnly=true;
                        f.show([card(title('Одноразовое приглашение','exits'),hint('Передайте код лично в течение 15 минут. Один код подходит только одному роутеру. После закрытия код не показывается.'),value)],buttons([action('Скрыть',draw)]));
                        return;
                    }
                    if(res?.published){draw();f.message.textContent='Персональный каталог обновлён.';return;}
                    if(res?.link){
                        const value=area('',res.link);value.readOnly=true;
                        f.show([card(title('Личная ссылка VLESS','exits'),hint('Передайте её по защищённому каналу. В ссылке есть доступ к выходу.'),value)],buttons([action('Скрыть',draw)]));
                        return;
                    }
                    if(!res?.job)throw res?.error||'Нет подтверждения запуска. Проверьте состояние.';
                    jobID=res.job;
                    for(let i=0;i<120;i++){
                        f.message.textContent='Выполняю операцию…';
                        await new Promise(resolve=>setTimeout(resolve,1000));
                        await load();
                        if(data.job?.id!==jobID||data.job.state!=='running')break;
                    }
                    draw();
                    if(op==='export'&&data.job?.id===jobID&&data.job.state==='done'){
                        const blob=await api.downloadBackup();
                        if(await hashFile(blob)!==data.job.hash)throw 'Файл неполный или заменён. Подготовьте комплект повторно.';
                        const a=el('a');a.href=URL.createObjectURL(blob);a.download=request.name.replace(/\.wrn$/,'.wrb');
                        a.click();setTimeout(()=>URL.revokeObjectURL(a.href),60000);
                        f.message.textContent='Комплект проверен и передан браузеру. Для восстановления понадобится отдельный ключ.';
                    }
                }),'primary','shield');
                const note={policy:request.policy?.prune?'После полной копии Warren сможет удалять старые версии в выбранном хранилище. Сохранятся минимум две проверенные копии и история прав.':'Старые версии будут храниться без автоматической очистки.',
                    import:'Проверим ключ и содержимое, затем поместим файлы в пустое локальное хранилище. Для применения профиля потребуется отдельное подтверждение.',
                    export:'В файл войдут выбранная версия, связанные файлы VPS и актуальная история отзывов. Храните ключ отдельно.',
                    invite:'Потребуется установленный сервис каталога на входном VPS и подтверждённая копия. Приглашение на 15 минут даёт доступ только к этому выходу.', 'publish-client':'Обновится запись на VPS. На втором роутере получите каталог и подтвердите изменение профиля.', 'check-client':'Сверим DNS на роутере с текущим адресом входа и проверим допуск клиента на конечном VPS по SSH. Проверку можно повторять после обновления DNS.',replace:'Старый вход должен быть изолирован. Проверенные выходы сменят адрес Москвы. На время смены возможен разрыв. DNS переключите отдельно.',
                    preflight:'Проверим SSH и доступность зависимых служб без изменения VPS.',
                    link:'После изменения профиля сначала создайте свежую копию со всеми подтверждёнными входами.',
                    client:'Создаст отдельную постоянную службу на паре VPS. Для подключения нужны свободные порты и правила сетевого экрана.',
                    restore:'Для активных клиентов сначала проверим права по SSH на конечном VPS. Будут восстановлены профиль, настройки модулей и привязки VPS. Маршрутизация останется выключенной до отдельного запуска.',
                    revoke:'Соединения этого клиента будут остановлены. Для повторного подключения понадобятся новые ключи.',
                    configure:'Сохраните ключ отдельно от NAS и роутера. Без него старые архивы не откроются. В новом пустом локальном хранилище автоматически включится очистка старых версий.'};
                f.show([card(title(labels[op],'system'),hint(note[op]||'Операция выполняется на роутере.'),
                    request.share?.local?row('Хранилище','На роутере'):request.share?row('NAS',request.share.host+' / '+request.share.folder):null,
                    op==='import'?row('Файл',chosen.name):null,
                    request.policy?row('Хранилище',data.local?'На роутере':'На NAS'):null,
                    request.policy?.prune?hint('Дней · '+request.policy.days+' / недель · '+request.policy.weeks+' / месяцев · '+request.policy.months+' / обновлений · '+request.policy.updates+' / '+(request.policy.limit?request.policy.limit+' МиБ':'без лимита')):null,
                    request.name?row('Архив',request.name):null,request.pair?row('Пара',request.pair):null,
                    request.client?row(request.invited?'Клиент Warren 2':'Клиент VLESS',request.client+' · '+request.host+' · '+request.port):null,
                    request.id?row('Клиент',data.clients?.find(x=>x.id===request.id)?.name):null,
                    request.ip?row('Новый адрес',request.ip):null)],buttons([action('Назад',draw),confirm]));
            }));
        }
        async function load(){
            const res=await api.services();if(!res?.backup)throw 'Обновите ядро и интерфейс Warren.';
            data=res.backup;pairs=(res.pairs||[]).filter(x=>!x.invalid);
            const j=data.job;
            if(j?.state==='done'&&(j.op==='list'||j.op==='import')){names=j.files||[];selected=names[0]||'';}
            if(jobID&&j?.id===jobID&&['done','partial'].includes(j.state)&&['save','configure','replace','revoke','client','retry'].includes(j.op)){names=[];selected='';}
            if(jobID&&j?.id===jobID&&j.state==='done'&&j.op==='configure'){editing=false;password.value=key.value='';}
            if(!data.ready)editing=true;
        }
        function scheduleCard(p){
            const values={};
            function toggle(k,label){
                const x=input('','','checkbox');x.checked=p[k];values[k]=x;
                return el('label','ack',x,label);
            }
            function number(k,label,min,max){
                const x=input('',String(p[k]),'number');x.min=min;x.max=max;x.step=1;x.required=true;values[k]=x;
                return field(label,x);
            }
            const at=input('',p.at,'time');at.required=true;values.at=at;
            return card(title('Расписание и хранение','clock'),
                box('fields',toggle('daily','Ежедневно'),field('Время UTC',at,'Для 03:00 по Москве выберите 00:00 UTC'),
                    toggle('changes','После изменения настроек'),number('delay','Пауза после последней правки, мин',1,1440)),
                toggle('before_vps','Создавать копию перед плановыми изменениями VPS'),
                toggle('prune','Удалять старые версии после полной копии'),
                box('fields',number('days','Дней',1,365),number('weeks','Недель',0,104),number('months','Месяцев',0,60),
                    number('updates','Копий перед обновлением',0,64),number('limit','Лимит, МиБ · 0 без ограничения',0,65536)),
                hint('Последняя версия каждого периода. При превышении лимита первыми удаляются старые копии. Две проверенные версии и история прав остаются.'),
                command('policy',()=>{
                    const policy={};
                    for(const [k,x] of Object.entries(values)){
                        if(!x.checkValidity())throw 'Проверьте время и допустимые значения полей.';
                        policy[k]=x.type==='checkbox'?x.checked:x.type==='number'?Number(x.value):x.value;
                    }
                    return {policy};
                }));
        }
        function draw(){
            const j=data.job,last=data.last,parts=[],options=[];
            if(j?.state)parts.push(box(j.state==='failed'||j.state==='partial'||j.state==='interrupted'?'alert':'stack',
                row(labels[j.op]||'Автоматическая копия',j.message||({done:'Завершено',interrupted:'Операция прервана',running:'Выполняется'}[j.state]||'Проверьте состояние'))));
            if(data.awg_pending)parts.push(hint('AWG ожидает запуска восстановленной маршрутизации. При ошибке Warren повторит запуск через две минуты.'));
            if(d.fresh&&j?.state==='done'&&j.op==='restore'){
                f.show(parts,[action('Открыть восстановленный профиль',()=>refresh())]);return;
            }
            if(editing&&!local&&!data.cifs)parts.push(card(title('Драйвер SMB','system'),hint('Для подключения к NAS нужен kmod-fs-cifs под ядро этой прошивки.'),command('install-cifs')));
            if(editing){
                const generate=action('Создать ключ',()=>{
                    const b=crypto.getRandomValues(new Uint8Array(32));
                    key.value=btoa(String.fromCharCode(...b)).replaceAll('+','-').replaceAll('/','_').replaceAll('=','');
                    key.type='text';
                });
                const mode=pick({local:'На роутере · забор по SSH',smb:'Домашний NAS · SMB 3'},local?'local':'smb');
                mode.onchange=()=>{local=mode.value==='local';password.value='';names=[];selected='';draw();};
                parts.push(card(title('Хранилище','system'),field('Куда записывать копии',mode),
                    hint(local?'Для восстановления загрузите один .wrb ниже или перенесите все .wrn по SSH в /etc/warren/archives.':'Отдельная общая папка NAS для одной установки. Доступ только из домашней сети.'),
                    local?null:box('fields',field('Адрес NAS',host),field('Общая папка',folder),field('Пользователь',user),field('Пароль',password,'Без запятой')),
                    field('Ключ восстановления',key,'Для старых копий используйте прежний ключ. Храните его отдельно.'),
                    d.fresh?null:generate,action('Показать или скрыть ключ',()=>{key.type=key.type==='text'?'password':'text';}),
                    d.fresh?null:command('configure',()=>({share:share()}))));
                if(d.fresh&&local&&data.transfer&&api.uploadBackup)parts.push(card(title('Перенос с другого роутера','router'),
                    field('Комплект Warren · .wrb',upload,'До 256 МиБ. Введите прежний ключ выше.'),command('import',()=>({share:share()}))));
            }else{
                parts.push(card(title('Основной Warren и VPS','system'),hint(data.local?'Архивы в /etc/warren/archives. Внешняя утилита может забрать все .wrn по SSH.':'Прямая запись в общую папку NAS.'),
                    ...backupSummary(data),
                    row('Последняя копия',last?.created?when(last.created):'Пока нет'),
                    last?.name?row('Архив',last.name):null,
                    last?.name?hint('Пар VPS · '+last.pairs+'   Клиентов · '+last.clients+'   Входов подтверждено по SSH · '+last.verified+' из '+last.expected):null,
                    command('save'),action('Настроить хранилище',()=>{editing=true;local=!!data.local;names=[];draw();})));
                if(data.policy)parts.push(scheduleCard(data.policy));
            }
            const file=pick(Object.fromEntries(names.map(x=>[x,x])),selected);
            file.onchange=()=>{selected=file.value;};
            const access=()=>editing?{share:share()}:{};
            const snap=()=>({name:file.value,...access()});
            parts.push(card(title('Версии копий','system'),command('list',access),
                names.length?field('Версия · UTC',file):j?.op==='list'&&j.state==='done'?hint('Копий не найдено.'):null,
                names.length?command('verify',snap):null,
                !editing&&data.transfer&&api.downloadBackup&&(names.length||last?.name)?command('export',()=>({name:names.length?file.value:last.name})):null,names.length&&d.fresh?command('restore',snap):null));
            if(!d.fresh&&!editing&&pairs.length){
                const pair=pick(Object.fromEntries(pairs.map(x=>[x.name,x.name])),pairID||pairs[0].name);
                pair.onchange=()=>{pairID=pair.value;};
                parts.push(card(title('Москва и конечный VPS','services'),field('Пара для операций ниже',pair)));
                parts.push(card(title('Клиенты VLESS','exits'),
                    ...(data.clients||[]).map(x=>{
                        const get=()=>({pair:x.pair,id:x.id});
                        return row(x.name,x.pair+' · '+x.port+' · '+({active:'Работает',revoked:'Отозван',revoking:'Отзыв не завершён',prepared:'Подготовлен'}[x.phase]||'Проверить'),
                            box('actions',x.phase==='active'?command('check-client',get):null,x.phase==='active'&&x.invited?command('publish-client',get):null,x.phase==='active'?command(x.invited?'invite':'link',get):x.phase==='prepared'?command('retry',get):null,x.phase!=='revoked'?command('revoke',get):null));
                    }),
                    el('label','ack',invited,'Выдавать через приглашение Warren 2'),
                    hint('Для приглашений установите службу каталога на VPS. Один клиент получает один личный Hop. Для Warren 1 оставьте обычный VLESS.'),
                    field('Имя клиента',client,identityHint),field('Адрес VLESS',address,'Для переноса на другой IP укажите постоянное DNS-имя.'),
                    field('Порт',port,'Нужны три свободных порта подряд. Для клиента откройте только первый.'),field('Разрешённый IPv4 клиента',source,'Пустое поле позволяет динамический IP при наличии ключа VLESS.'),
                    command('client',()=>({invited:invited.checked,pair:pair.value,client:client.value.trim(),host:address.value.trim(),port:port.valueAsNumber,source:source.value.trim()}))));
                if(names.length){
                    const fenced=el('input');fenced.type='checkbox';
                    function replacement(){
                        if(!fenced.checked)throw 'Сначала изолируйте старый VPS.';
                        const parts=pub.value.trim().split(/\s+/);
                        return {pair:pair.value,name:file.value,ip:ip.value.trim(),pin:pin.value.trim(),public:parts[0]==='ssh-ed25519'?parts[1]:parts[0],fenced:true};
                    }
                    parts.push(card(title('Замена московского VPS','system'),hint('Будут перенесены все пары с этим московским входом. Используется прежний ключ доступа владельца. Разрешите его на новом сервере. Отпечаток хоста сверьте через консоль провайдера.'),
                        field('IPv4 нового VPS',ip),field('Открытый ключ хоста Ed25519',pub),field('Отпечаток хоста',pin),
                        el('label','ack',fenced,'Старый сервер отключён или изолирован'),
                        command('preflight',replacement),command('replace',replacement)));
                }
            }
            options.push(action('Обновить состояние',()=>f.run(async()=>{await load();draw();})));
            f.show(parts,buttons(options));
        }
        f.run(async()=>{await load();draw();});
    }
    function system(){
        const modules=[
            ['Mihomo',d.engine,'Движок'],['DNS и FakeIP','Управляемый клиент, системный DNS остаётся в OpenWrt','Ядро'],
            ['AmneziaWG и QoS','Входящие клиенты, конфиги, скорость и приоритет','По наличию'],
            ['ViVPN','Дополнительный выход со своей авторизацией','Плагин'],
            ['Telegram','Уведомления и разрешённые команды','По наличию'],
            ['Резервные копии','Профиль, клиенты и управляемые VPS','SSH / SMB']];
        return [api.servicePlan?action('Копии и восстановление',backupPage):null,card(title('Компоненты','system'),...modules.map(([n,sub,tag])=>row(n,sub,badge(tag))),link('Управление службами','services')),writable()?action('Настроить DNS',editDNS):null,info('Системные настройки','WAN, локальная сеть и доступ администратора остаются в OpenWrt. Просмотр панели не меняет параметры сети.'),link('Открыть мастер','setup')];
    }
    function health(){
        const exportFile=()=>{
            const fields=['core','engine','revision','plan_revision','aligned','guard_present','runtime_healthy','dns_ready','group_gates','capture_present','boot_protection_valid','observation_valid','engine_ready','wan_up','fw4_present','pending','priority_gate','cache_identity_valid','conflicts'];
            const report=Object.fromEntries(fields.map(k=>[k,d[k]]));
            report.observed=last.toISOString();
            const a=el('a');a.download='warren-status.json';a.href=URL.createObjectURL(new Blob([JSON.stringify(report,null,2)],{type:'application/json'}));
            a.click();setTimeout(()=>URL.revokeObjectURL(a.href),5000);
        };
        const answer=hint('Mihomo запросит IPv4 для example.org и проверит ответ на новое случайное имя в этом домене. Маршруты останутся прежними.');
        const resolve=action('Проверить DNS для сайтов',async()=>{
            resolve.disabled=true;
            answer.textContent='Проверяю ответ DNS…';
            try{
                const r=await api.entries(d.sequence,'@dns',0,'','');
                if(typeof r?.resolver_answer!=='boolean')throw Error();
                const site=r.resolver_answer?'Получен публичный IPv4 для example.org.':'Нет публичного IPv4 для example.org.';
                const fresh=r.resolver_fresh===true?'На новое имя получен ожидаемый ответ DNS.':
                    r.resolver_fresh===false?'Ответ на новое имя не подтверждён. Проверьте внешний DNS и канал провайдера.':
                    'Проверка нового имени недоступна в этой версии.';
                answer.textContent=site+' '+fresh+(r.resolver_answer&&r.resolver_fresh!==true?' IPv4 мог сохраниться в кэше.':'');
            }catch{answer.textContent='Результат неизвестен. Обновите состояние и повторите проверку.';}
            finally{resolve.disabled=false;}
        });
        return [card(box('line',title('Проверки маршрутизатора','health'),btn('Скачать отчёт',exportFile,'secondary','down')),...tests().map(([a,b,c])=>row(a,c,state(b)))),
            api.entries&&active()?card(title('DNS для сайтов','health'),answer,resolve):null,
            card(title('Журнал операций','clock'),row('Желаемая ревизия','Сохранённая версия профиля',badge('№'+d.revision)),
                row('План на экране',d.aligned?'Совпадает с активной и желаемой ревизиями':'Сверьте активную и желаемую версии',badge(d.plan_revision?'№'+d.plan_revision:'—')),
                row('Последний результат','Историческая запись, состояние выше измерено отдельно',badge(({degraded:'Сбой',committed:'Принято',rolled_back:'Откат',recovered:'Восстановлено'})[d.last]||d.last||'—')),
                row('Текущая операция','',badge(d.pending?d.phase:'Завершена',d.pending?'warn':'')))];
    }
    function screen(){
        if(page==='health')return health();
        if(page==='system')return system();
        if(d.plan_error)return [info('План не подтверждён','Не удалось сверить данные поколения. Изменения недоступны.'),link('К диагностике','health')];
        switch(page){
        case 'home':return home();
        case 'groups':return groupScreen();
        case 'exits':case 'ai':return groups(page==='ai');
        case 'lists':case 'rules':return catalog(page==='rules');
        case 'setup':return setup();
        case 'services':return [services()];
        case 'users':return [card(title('Под управлением Warren','users'),...d.managed_sources.map(x=>row(x,d.interfaces.join(', ')+' · '+deviceSummary(deviceAt(x)),writable()?action('Права устройства',()=>deviceEdit(x)):badge('IPv4','blue'))),hint('Область из профиля. Подключение устройства сейчас не проверяется.')),
            services()];
        case 'peers':return [card(title('Связанные роутеры','peers'),hint('Обмен приглашениями AWG пока недоступен. Доступ к ресурсам, резервный маршрут и администрирование требуют отдельных разрешений.'),
            row('Доступ к ресурсам','Выбранный сервер и порты',badge('В проекте')),row('Raining Day','Резерв до восстановления собственного пула',badge('В проекте')),row('Удалённое управление','Только согласованные операции',badge('В проекте')))];
        }
    }
    let portalTimer, portalPolls=0;
    function portal(main){
        const expanding=d.next==='expand';
        const waiting=['working','reboot','offline'].includes(d.status);
        const retry=['failed','interrupted'].includes(d.status);
        const check=btn('Обновить',()=>{portalPolls=0;refresh();},'secondary','refresh');
        if(api.preview)main.append(box('demo','ДЕМО · Подготовка и перезагрузки имитируются.'));
        main.append(box('head',el('h2','','Подготовка роутера'),check),
            box('steps',...['Хранилище','Компоненты','Профиль','Запуск'].map((s,i)=>text((i+1)+' · '+s,
                i===(expanding||d.status==='reboot'?0:1)?'chosen':''))));
        if(waiting){
            const paused=d.status==='offline';
            main.append(card(title(paused?'Ожидаю подключения':d.status==='reboot'?'Расширение раздела':'Идёт подготовка','refresh'),
                hint('Не выключайте питание. Во время расширения возможны несколько перезагрузок и разрыв связи с LuCI. Проверка состояния не запускает операцию повторно.'),
                hint('После перезагрузки может потребоваться повторный вход в LuCI.'),
                paused?action('Вернуться в LuCI',()=>location.reload()):null));
            if(portalPolls++<120)portalTimer=setTimeout(()=>{if(host.isConnected)refresh();},3000);
            return;
        }
        portalPolls=0;
        const space=d.free_kb>=1048576?(d.free_kb/1048576).toFixed(1)+' ГиБ':Math.floor(d.free_kb/1024)+' МиБ';
        main.append(card(title('NanoPi R5S / R5C','router'),row('OpenWrt 25.12.7','LuCI и rpcd',badge('Панель доступна','good')),
            row('Свободно на диске','Для установки нужно 128 МиБ',badge(space,d.free_kb>=131072?'good':'warn')),
            row('Пакеты OpenWrt','ip-full и kmod-nft-tproxy',badge('Через apk')),
            row('Warren Core и Mihomo','Сжатый комплект хранится на роутере',badge('В комплекте','blue'))));
        if(d.next!=='expand'&&d.next!=='install'){
            main.append(card(title('Проверьте раздел eMMC','warn'),hint('Размер или состояние диска не позволяют продолжить автоматически. Изменение разметки заблокировано.')));
            return;
        }
        if(retry)main.append(box('alert',d.status==='interrupted'?'Предыдущий шаг прервался. Сверьте состояние перед повтором.':'Шаг не завершён. Проверьте WAN, время роутера, доступ к apk и свободное место.'));
        const panel=card(title(expanding?'Расширить раздел eMMC':'Установить компоненты','system'),
            hint(expanding?'Warren загрузит утилиты разметки, расширит корневой раздел и файловую систему ext4. Это изменение диска. Сохраните резервную копию заранее.':'На R5C установите локальные пакеты заранее. На R5S нужен интернет на WAN. Warren проверит комплект и откроет создание профиля. Маршрутизация останется выключенной.'));
        main.append(panel);
        if(!api[d.next]){
            panel.append(hint(api.needTLS?'Откройте LuCI по HTTPS.':'Нужны права записи в LuCI.'));
            return;
        }
        const stage=d.next;
        const start=btn(expanding?'Расширить и перезагрузить':'Установить компоненты',async()=>{
            if(busy)return;
            busy=true;start.disabled=true;app.inert=true;clearTimeout(portalTimer);
            try{
                const result=await api[stage]('warren-'+stage);
                d.status=result?.accepted?'working':'offline';
            }catch{d.status='offline';}
            finally{busy=false;app.inert=false;}
            render();
            await refresh();
        },'primary','arrow');
        if(expanding){
            const confirm=input('','','checkbox');
            start.disabled=true;
            confirm.onchange=()=>{start.disabled=!confirm.checked;};
            panel.append(el('label','ack',confirm,'Разрешаю изменить раздел eMMC и перезагрузить этот R5S.'));
        }
        panel.append(box('actions',start));
    }


    let appliedRevision=null;
    function render(){
        clearTimeout(serviceTimer);clearTimeout(portalTimer);
        app.replaceChildren();app.classList.toggle('first-use',!!(d?.fresh||d?.portal));
        if(!d){app.append(box('empty',title('Warren 2.0','logo'),hint(error||'Получаю состояние роутера…'),error?btn('Повторить',()=>refresh(),'primary','refresh'):null));return;}
        const nav=el('nav','',box('brand',box('logo',icon('logo')),'Warren',text('2.0')));
        nav.setAttribute('aria-label','Warren');
        for(const key of Object.keys(names)){
            if(d.fresh||d.portal)continue;
            if(['home','users','health'].includes(key))nav.append(text(({home:'Маршрутизация',users:'Сеть',health:'Управление'})[key],'section'));
            const button=btn(names[key],()=>go(key),key===page?'current':'',key);
            if(key===page)button.setAttribute('aria-current','page');
            nav.append(button);
        }
        nav.append(box('foot',icon('router'),box('',el('b','','NanoPi R5S / R5C'),text('OpenWrt 25.12.7','small'))));
        if(d.portal){
            const main=el('main');
            app.append(nav,main);
            portal(main);
            return;
        }
        const update=btn('Обновить',()=>refresh(),'secondary','refresh');
        update.title='Обновить состояние';
        const ok=ready(d);
        const heading=box('head',box('',box('line',el('h2','',names[page]),badge(ok?'Защита активна':d.setup?'Ожидает запуска':'Требует внимания',ok?'good':'warn')),
            text((d.staged&&d.plan_revision?'Активна ревизия '+d.plan_revision+' · подготовлена '+d.revision:'Ревизия '+d.revision)+'  ·  Снимок в '+last.toLocaleTimeString('ru-RU'),'small')),update);
        const main=el('main','',heading);
        if(api.preview)main.append(box('demo',text('ДЕМОНСТРАЦИЯ · учебные данные'),btn('Мастер установки',()=>go('setup'),'link','setup')));
        if(!ok && page!=='health'&&page!=='setup')main.append(btn(d.setup?'Профиль подготовлен. Перейти к первому запуску':'Проверить состояние и ограничения',()=>go(d.setup?'setup':'health'),'alert','warn'));
        if(d.enabled&&!d.pending&&d.observation_valid){
            let problem='';
            if(!d.wan_up)problem='WAN недоступен. Проверьте связь с провайдером. Управление в локальной сети доступно.';
            else if(d.dns_ready===false)problem='Локальный DNS Mihomo не ответил. Warren восстанавливает маршрутизацию.';
            else if(active()&&gate(d.probe_group)==='blocked')problem='Общий выход закрыт до проверки IP. Прямые правила активны. Warren повторит проверку автоматически.';
            else if(d.protection==='hold')problem='Защита удерживает трафик. Проверьте движок, DNS и доступность выхода в диагностике.';
            if(problem)main.append(box('alert',problem));
        }
        if(d.groups.some(g=>closedVPN(d,g)))main.append(box('alert','ViVPN недоступен. Доступ к корпоративным ресурсам закрыт.'));
        if(appliedRevision!=null){
            const note=box('applied','Изменения применены. Активна ревизия '+appliedRevision+'.');
            note.setAttribute('role','status');
            main.append(note);
            appliedRevision=null;
        }
        if(error){main.append(box('alert',error));error='';}
        if(api.needTLS)main.append(box('alert','Для настройки откройте LuCI по HTTPS.'));
        if(d.fresh){
            app.append(nav,main);
            if(writable()){
                firstProfile();
                if(api.servicePlan)main.append(action('Восстановить из копии',backupPage));
            }
            else main.append(hint('Для создания профиля нужен доступ на запись в LuCI по HTTPS.'));
            return;
        }
        if(d.staged)main.append(box('alert',d.last==='rolled_back'?'Предыдущий маршрут восстановлен. Новые изменения начнутся с активного профиля.':'Подготовленная версия отличается от активной. Новые изменения заменят её после подтверждения.'));
        main.append(...screen());
        app.append(nav,main);
        const tab=nav.querySelector('.current');
        if(tab&&nav.scrollWidth>nav.clientWidth)nav.scrollLeft=tab.offsetLeft-nav.clientWidth/2+tab.offsetWidth/2;
    }
    async function waitJob(job){
        for(let i=0;i<150;i++){
            await new Promise(resolve=>setTimeout(resolve,1000));
            const status=await api.progress(job);
            if(status?.result==='done')return;
            if(status?.result==='failed'){error='Проверка не пройдена. Посмотрите состояние маршрута и диагностику.';return;}
            if(status?.result!=='running')throw Error();
        }
        throw Error();
    }
    // A completed job can precede the supervisor's first healthy observation.
    // Poll snapshots only. Never resend a start or commit on a stale result.
    async function settle(next){
        const revision=next?.revision;
        const notice=box('alert','Запуск завершён. Ожидаю готовности перехвата и выходов…');
        app.querySelector('main')?.prepend(notice);
        const until=Date.now()+45000;
        while(next?.schema===1&&next.revision===revision&&next.enabled&&next.aligned&&!next.plan_error&&!ready(next,true)){
            if(Date.now()>=until){
                error='Готовность маршрута не подтверждена за 45 секунд. Проверьте диагностику.';
                break;
            }
            await new Promise(resolve=>setTimeout(resolve,1500));
            if(!host.isConnected)break;
            next=await api.overview();
        }
        return next;
    }
    async function refresh(start=false,expectedRevision=null){
        if(busy)return;busy=true;const id=++request;
        app.inert=true;app.setAttribute('aria-busy','true');
        try{
            let next;
            if(start){
                app.querySelector('main').replaceChildren(box('alert','Проверяю DNS, выход и автозапуск…'));
                next=await api.start(d.sequence);
                if(next?.job){await waitJob(next.job);next=await api.overview();}
            }else next=await api.overview();
            if((start||expectedRevision!=null)&&!error)next=await settle(next);
            if(next?.schema!==1||id!==request)throw Error();
            if(!d)error='';
            if(expectedRevision!=null&&!error){
                if(next.revision===expectedRevision&&next.plan_revision===expectedRevision&&
                    !next.staged&&next.last==='committed'&&ready(next,true))appliedRevision=expectedRevision;
                else error='Не удалось подтвердить активацию ревизии '+expectedRevision+'. Проверьте текущий профиль перед следующей правкой.';
            }
            d={lists:[],rules:[],groups:[],selected:{},via:{},...next};last=new Date();
            if(start)page=d.setup?'setup':'home';else if(d.fresh||first&&d.setup)page='setup';
            first=false;
        }catch{
            if(d?.portal){d.status='offline';return;}
            d=null;error=start?'Результат запуска неизвестен. Обновите статус без повтора команды.':'Нет подтверждённого ответа Warren. Проверьте подключение и права LuCI.';
        }finally{app.inert=false;app.removeAttribute('aria-busy');busy=false;render();}
    }
    refresh();
}
