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
        logo:'M2 5l5 14h2l3-8 3 8h2l5-14M9 5l3 6 3-6',
        home:'M3 3h7v7H3zM14 3h7v7h-7zM3 14h7v7H3zM14 14h7v7h-7z',
        exits:'M4 9a3 3 0 1 0 0 6 3 3 0 1 0 0-6M7 12h3c5 0 1-7 6-7h5m-3-3 3 3-3 3M10 12c5 0 1 7 6 7h5m-3-3 3 3-3 3',
        ai:'M10 3q0 8-8 9 8 1 8 9 1-8 9-9-8-1-9-9M19 2v6m-3-3h6',
        rules:'M3 6h5m4 0h9M3 12h11m4 0h3M3 18h5m4 0h9M8 4h4v4H8zM14 10h4v4h-4zM8 16h4v4H8z',
        lists:'M9 5h12M9 12h12M9 19h12M3 5h1M3 12h1M3 19h1',
        users:'M2 18h11M3 15V5h15v3M15 10h6v11h-6zM18 18v.1M6 21h4',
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
    const names={home:'Обзор',exits:'Выходы',ai:'AItools',rules:'Правила',lists:'Списки',users:'Устройства и AWG',peers:'Роутеры',health:'Диагностика',system:'Система',setup:'Мастер запуска'};
    const phase={block:'Блокировка',exclusion:'Исключение',priority:'Приоритет',device:'Устройство',normal:'Общее правило'};
    const kind={'domain-suffix':'Домен и поддомены','domain-exact':'Точное имя','domain-regex':'Шаблон','ipv4-cidr':'IPv4 / CIDR'};
    const groupName=g=>g===d.priority_group?'AItools':g===d.probe_group?'Общий пул':g;
    const label=r=>r.action==='direct'?'Напрямую':r.action==='block'?'Блокировка':groupName(r.group_ref||r.group);
    let d, page='home', last, busy=false, first=true, step=0, error='', request=0;
    const go=k=>{page=k;step=0;render();if(app.getBoundingClientRect().top<0)app.scrollIntoView({block:'start'});};
    const link=(v,k)=>btn(v,()=>go(k),'link','arrow');
    const card=(...kids)=>el('section','card',...kids);
    const row=(a,b,c)=>box('row',box('grow',el('b','',a),b?hint(b):null),c);
    const active=(v=d)=>v.enabled && v.runtime_healthy && v.guard_present && v.capture_present && v.wan_up && v.fw4_present && v.observation_valid && !v.pending && v.protection==='active' && !v.plan_error;
    const ready=v=>active(v)&&v.boot_protection_valid&&v.aligned&&(!v.priority_group||v.priority_gate==='enabled');
    function tests(){
        return [['WAN',d.observation_valid?d.wan_up:null,'Состояние внешнего интерфейса'],
            ['Firewall',d.observation_valid?d.fw4_present:null,'Штатная таблица fw4'],
            ['Защита от обхода',d.guard_present,'Правила блокировки прямой пересылки IPv4 и IPv6'],
            ['Перехват',d.capture_present,'TProxy и перенаправление DNS'],
            ['Mihomo',d.engine_ready,d.engine],
            ['Готовность маршрута',d.runtime_healthy,'Поколение, процесс, таблица маршрутов, DNS и кэш'],
            ['Кэш FakeIP',d.cache_identity_valid,'Привязка файла к активному поколению'],
            ['Защита при загрузке',d.boot_protection_valid,'Конфликтов конфигурации · '+d.conflicts]];
    }
    const state=v=>v==null?badge('Нет данных'):v?badge('В норме','good'):badge('Проверить','warn');
    const info=(a,b)=>box('note',icon('lock'),box('',el('b','',a),hint(b)));
    function routeMap(){
        const paths=[['Напрямую','globe',d.wan_up?'Через WAN':'WAN недоступен','direct'],['Общий пул','exits',d.selected[d.probe_group]||'Нет выбора','general']];
        if(d.priority_group) paths.push(['AItools','ai',d.priority_gate==='blocked'?'Заблокировано':d.priority_gate==='enabled'?d.selected[d.priority_group]||'Нет выбора':'Нет данных','ai']);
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
                if(!reply?.decision)throw Error();
                const r=reply.decision;
                const restricted=r.group_ref&&r.group_ref===d.priority_group&&d.priority_gate==='blocked';
                out.replaceChildren(box('answer',icon('exits'),box('grow',el('b','',r.state==='matched'?label(r)+(restricted?' · заблокировано':''):'Недостаточно данных'),
                    hint((r.rule_id?'Правило '+r.rule_id+' · ':'')+'план №'+reply.plan_revision+' · '+r.reason))));
            }catch{out.replaceChildren(hint('Не удалось проверить. Уточните адрес и обновите состояние.'));}
            finally{run.disabled=false;}
        };
        return card(title('Куда пойдёт запрос?','search'),hint('Проверка по правилам профиля без обращения к сайту.'),form,out);
    }
    function home(){
        const sum=d.lists.reduce((v,x)=>v+x.count,0);
        const stats=box('stats');
        for(const [key,name,value,sub] of [
            ['exits','Выходы',new Set(d.groups.flatMap(g=>g.members)).size,'Групп · '+d.groups.length],
            ['lists','Списки',d.lists.length,'Записей · '+num(sum)],
            ['rules','Правила',d.rules.length,'По порядку обработки'],
            ['health','Защита',d.guard_present?'Включена':'Проверить',d.boot_protection_valid?'Автозапуск защищён':'Проверьте автозапуск']]){
            stats.append(btn(box('stat',box('line',text(name),icon(key)),el('strong','',String(value)),text(sub,'small')),()=>go(key),'metric'));
        }
        const status=card(box('line',title('Состояние'),link('Все проверки','health')),
            ...[0,4,6,7].map(i=>{const [a,v]=tests()[i];return row(a,'',state(v));}));
        return [stats,routeMap(),box('two',checker(),status)];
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

    // Keep draft controls in this view only. No URL state, storage or background writes.
    function editor(name){
        const main=app.querySelector('main');
        const body=box('stack'),message=box('message'),actions=box('actions');
        message.setAttribute('role','status');
        const cancel=action('Отмена',render);
        const show=(parts,buttons)=>{
            body.replaceChildren(...parts);
            actions.replaceChildren(...buttons,...(d.fresh?[]:[cancel]));
            message.replaceChildren();
        };
        main.replaceChildren(box('head',el('h2','',name),badge(d.fresh?'Новая установка':'Ревизия '+d.revision,'blue')),body,message,actions);
        if(api.preview)main.prepend(box('demo','ДЕМО · Только учебные данные. Вместо ссылки введите слово «пример».'));
        if(main.getBoundingClientRect().top<0)main.scrollIntoView();
        let waiting=false;
        async function run(task){
            if(waiting)return;
            waiting=true;app.inert=true;
            message.textContent='Пожалуйста, подождите…';
            try{await task();}
            catch(e){
                message.textContent=typeof e==='string'?e:'Нет подтверждённого ответа. Обновите состояние перед повтором.';
                if(typeof e!=='string'||actions.querySelector('button.primary:disabled'))message.append(action('Обновить состояние',()=>refresh()));
            }
            finally{app.inert=false;waiting=false;}
        }
        const review=(make,back)=>btn('Проверить изменения',()=>run(async()=>{
            const change=make();
            const payload=JSON.stringify({...change,sequence:d.sequence});
            if(new TextEncoder().encode(payload).length>24576)throw 'Изменения больше 24 КиБ. Добавьте строки частями.';
            const plan=await api.prepare(payload);
            if(!plan?.token)throw plan?.error||'Проверка не пройдена. Проверьте соединение и права.';
            const save=btn(plan.apply?'Применить и проверить':'Сохранить профиль',()=>run(async()=>{
                save.disabled=true;
                const result=await api.commit(payload,plan.token);
                if(result?.job){
                    message.textContent='Проверяю маршрут и внешний IP…';
                    await waitJob(result.job);
                }else if(!result?.saved)throw result?.error||'Результат неизвестен. Обновите состояние без повторной записи.';
                if(!plan.apply){page='setup';step=0;}
                await refresh(false,!!result?.job&&!error);
            }),'primary','shield');
            const verbs={create:'Создать',replace:'Заменить',add:'Добавить строки',remove:'Убрать строки',delete:'Удалить с правилом'};
            show([...(d.fresh?[wizardSteps(3)]:[]),card(title('Проверка профиля №'+plan.revision,'rules'),
                row('Клиент',plan.managed_sources.join(', '),badge('IPv4')),
                ...(change.lists||[]).map(x=>row(x.id,verbs[x.op]+(x.phase?' · '+phase[x.phase]:''),badge(x.op==='delete'?'Удаление':num(plan.lists.find(l=>l.id===x.id)?.count||0)+' записей'))),
                ...(change.exits||[]).map(x=>row(x.id,x.remove?'Удалить выход':(x.group==='transit'?'Транзит':x.via?'Через '+x.via:'Без транзита'),badge(x.remove?'Удаление':'VLESS'))),
                ...plan.groups.map(g=>row(g.id===plan.priority_group?'AItools':'Общий пул',g.members.join(', '),badge(g.mode==='select'?'Выбран '+g.members[0]:'Автовыбор','blue'))),
                ...(change.groups||[]).filter(g=>g.allowed).map(g=>row('Допустимые IPv4 · '+(g.group==='ai'?'AItools':'общие'),g.allowed.join(', '))),
                change.full!=null?row('Режим',change.full?'Полный туннель клиента':'По спискам'):null,
                ...(change.groups||[]).filter(g=>g.mode==='urltest').map(g=>row('Проверка выходов',g.interval_seconds+' с · тайм-аут '+g.timeout_ms+' мс')),
                change.dns?row('Начальный DNS',change.dns):null,
                change.dns?row('DNS для запросов',change.upstream||change.dns):null),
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
            const data=await api.entries(d.sequence,'',0);
            if(!data?.dns||!data.upstream)throw 'Для редактирования нужен один начальный DNS и один DNS для запросов.';
            dns.value=data.dns;upstream.value=data.upstream===data.dns?'':data.upstream;
            draw();
        });
    }
    function firstProfile(){
        const f=editor('Создание профиля');
        const client=input('IPv4 устройства'),dns=input('IPv4 DNS','1.1.1.1'),upstream=input('https://9.9.9.9/dns-query');
        const mode=pick({split:'Только по спискам',full:'Полный туннель клиента'});
        const link=secret(),ip=input('IPv4 общего выхода'),relay=secret();
        const ai=input('','','checkbox'),aiLink=secret(),aiIP=input('IPv4 выхода AItools'),aiDomains=area('',aiDefaults);
        const proxy=area('example.org'),direct=area('Локальные сервисы'),block=area('Нежелательные домены'),cidr=area('203.0.113.0/24');
        const aiSection=box('fields',field('Ссылка AItools',aiLink),field('Разрешённые IPv4 AItools',aiIP,ipHint));
        aiSection.hidden=true;ai.onchange=()=>{aiSection.hidden=!ai.checked;};
        function change(){
            const exits=[{id:'main',group:'general',link:link.value}];
            const groups=[{group:'general',mode:'select',allowed:addresses(ip)}],lists=[];
            if(relay.value){exits[0].via='bridge';exits.push({id:'bridge',group:'transit',link:relay.value});}
            if(ai.checked){
                exits.push({id:'ai-main',group:'ai',link:aiLink.value});
                groups.push({group:'ai',mode:'select',allowed:addresses(aiIP)});
                lists.push(newList('ai-domains','priority',aiDomains.value));
            }
            for(const [id,role,x] of [['proxy','normal',proxy],['direct','exclusion',direct],['blocked','block',block],['proxy-ip','normal',cidr]]){
                if(x.value.trim())lists.push(newList(id,role,x.value,id==='proxy-ip'?'ipv4-cidr':'domain-suffix'));
            }
            if(mode.value==='split'&&!proxy.value.trim()&&!cidr.value.trim())throw 'Укажите домены или IPv4 для общего выхода.';
            return {client:client.value.trim(),dns:dns.value.trim(),upstream:upstream.value.trim(),full:mode.value==='full',exits,groups,lists};
        }
        function stepAt(i){
            const steps=wizardSteps(i);
            const pages=[
                card(title('Локальная сеть','router'),row(d.prefix,'Роутер '+d.lan+' · br-lan',badge('R5S','blue')),
                    field('IPv4 клиента',client,'Закрепите адрес за устройством в DHCP OpenWrt.'),resolverFields(dns,upstream),
                    field('Режим маршрутизации',mode),hint('Один клиент IPv4. После включения транзит IPv6 будет закрыт для всего br-lan.')),
                box('stack',card(title('Основной выход','exits'),field('Ссылка VLESS Reality',link,linkHint),
                    field('Разрешённые IPv4',ip,ipHint),field('Ссылка транзитного узла · необязательно',relay,'Добавьте второй VLESS Reality, если основной выход доступен через промежуточный VPS.')),
                    card(title('AItools','ai'),el('label','ack',ai,'Отдельный выход для сервисов ИИ'),aiSection,
                        hint('Для AItools нужен другой внешний IP. При отказе этого выхода приоритетный трафик блокируется.'))),
                card(title('Куда направлять трафик','lists'),hint('По одной записи в строке. Домен включает поддомены. Сначала проверяются блокировки и исключения, затем AItools и общие правила.'),
                    box('fields',field('Через общий выход',proxy),field('IPv4 / CIDR общего выхода',cidr),field('Напрямую',direct),field('Блокировать',block)),
                    ai.checked?field('Домены AItools',aiDomains,'Пример можно полностью заменить.'):null)
            ];
            f.show([steps,pages[i]],[...(i?[action('Назад',()=>stepAt(i-1))]:[]),i<2?btn('Дальше',()=>{
                if(!i&&(!client.value.trim()||!dns.value.trim())){f.message.textContent='Нужны адрес клиента и DNS.';return;}
                if(i===1&&(!link.value||!ip.value.trim()||ai.checked&&(!aiLink.value||!aiIP.value.trim()))){f.message.textContent='Заполните ссылку и внешний IP каждого выхода.';return;}
                stepAt(i+1);
            },'primary','arrow'):f.review(change,()=>stepAt(2))]);
        }
        stepAt(0);
    }

    function editList(item){
        const f=editor(item?'Список · '+item.id:'Новый список');
        const name=input('my-domains'),type=pick(kind),role=pick({normal:'Общий выход',exclusion:'Напрямую',block:'Заблокировать',...(d.priority_group?{priority:'AItools'}:{})});
        const op=pick({add:'Добавить строки',remove:'Убрать строки',replace:'Заменить весь список',delete:'Удалить список вместе с правилами'});
        const lines=area('По одной записи в строке'),file=input('','','file');
        file.accept='.txt,text/plain';
        file.onchange=()=>f.run(async()=>{
            const doc=file.files[0];if(!doc)return;
            if(doc.size>23000)throw 'Файл больше 23 КБ. Добавьте строки частями.';
            lines.value=await doc.text();f.message.textContent='';
        });
        const contents=box('stack',field('Записи',lines,'Указывайте домены без https:// или IPv4 с длиной префикса.'),field('Загрузить текстовый файл',file,'До 23 КБ, UTF-8. Содержимое появится в поле выше.'));
        const view=card(title('Текущие записи','lists'));
        function load(offset){
            f.run(async()=>{
                const v=await api.entries(d.sequence,item.id,offset);
                if(!v?.entries)throw v?.error||'Не удалось получить список.';
                view.replaceChildren(box('line',title('Текущие записи','lists'),badge((offset+1)+'–'+v.next+' из '+v.total)),
                    el('pre','entries',v.entries.join('\n')),box('actions',
                        offset?action('Предыдущие',()=>load(pages.pop())):null,
                        v.next<v.total?action('Следующие',()=>{pages.push(offset);load(v.next);}):null));
                f.message.textContent='';
            });
        }
        const pages=[];
        op.onchange=()=>{contents.hidden=op.value==='delete';};
        function make(){
            const x=item?{id:item.id,op:op.value,...(op.value==='delete'?{}:{text:lines.value})}:newList(name.value.trim(),role.value,lines.value,type.value);
            return {lists:[x]};
        }
        function draw(){
            f.show([...(item?[view]:[]),card(title('Изменения','rules'),
                item?field('Действие',op):box('stack',field('Имя списка',name,identityHint),box('fields',field('Тип записей',type),field('Назначение',role))),contents)],[f.review(make,draw)]);
        }
        draw();if(item)load(0);
    }

    function editExit(role,id='',remove=false,settings=false){
        const ai=role==='ai',transit=role==='transit',group=d.groups.find(g=>g.id===(ai?d.priority_group:d.probe_group));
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
                if(!id&&[...bridges,...d.groups.flatMap(g=>g.members)].includes(entry.id))throw 'Имя выхода уже занято.';
                changes.exits=[entry];
                if(!transit&&!remove&&via.value){
                    entry.via=via.value;
                    if(via.value==='+'){
                        entry.via=relay.value.trim();
                        if([...bridges,...d.groups.flatMap(g=>g.members)].includes(entry.via))throw 'Имя транзита уже занято.';
                        changes.exits.push({id:entry.via,group:'transit',link:relayLink.value});
                    }
                }
                if(!transit&&d.via[id]&&d.via[id]!==entry.via&&Object.values(d.via).filter(v=>v===d.via[id]).length===1)
                    changes.exits.push({id:d.via[id],remove:true});
            }
            if(!transit){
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
            f.show([card(title(transit?'Транзит':ai?'AItools':'Общий пул',ai?'ai':'exits'),
                settings?box('stack',box('fields',field('Режим выбора',mode),selected),timing):remove?hint('Выход '+id+' будет удалён. Для группы нужен хотя бы один выход.'):
                box('stack',id?row(id,'Для замены введите новую ссылку.'):field('Имя выхода',name,identityHint),field('Ссылка VLESS Reality',link,linkHint),
                    transit?null:field('Транзит',via),transit?null:relayBox),
                transit?null:field('Разрешённые IPv4 всей группы',ip,ipHint+' При замене или удалении уберите устаревшие адреса.'),
                ai&&!group?field('Первый список AItools',domains):null)],[f.review(make,draw)]);
        }
        draw();
        if(!transit&&group)f.run(async()=>{
            const data=await api.entries(d.sequence,'',0);
            if(!data?.[role])throw 'Не удалось прочитать разрешённые адреса. Обновите состояние.';
            ip.value=data[role].join(', ');f.message.textContent='';
        });
    }
    function switchMode(){
        const full=!d.rules.some(r=>r.phase==='device');
        const f=editor('Маршрутизация устройства');
        function draw(){
            f.show([card(title(full?'Включить полный туннель':'Вернуться к спискам','rules'),
                hint(full?'Весь остальной трафик управляемого клиента пойдёт через общий пул. Исключения, блокировки и AItools сохранят приоритет.':'После проверки правил остальной трафик клиента пойдёт напрямую.'))],[f.review(()=>({full}),draw)]);
        }
        draw();
    }


    function groups(ai){
        const role=ai?'ai':'general';
        const nodes=[...new Set(Object.values(d.via))];
        const groups=d.groups.filter(g=>ai?g.id===d.priority_group:g.id!==d.priority_group);
        const cards=groups.map(g=>card(box('line',title(groupName(g.id),ai?'ai':'exits'),badge(g.mode==='urltest'?'Автовыбор':'Ручной выбор','blue')),
            ...g.members.map(id=>row(id,d.via[id]?'Через '+d.via[id]:'Без промежуточного узла',
                box('actions',d.selected[g.id]===id?badge('Выбран','good'):badge('В группе'),
                    writable()?action('Заменить',()=>editExit(role,id)):null,
                    writable()&&g.members.length>1?action('Удалить',()=>editExit(role,id,true)):null))),
            writable()?box('actions',action('Добавить выход',()=>editExit(role)),action('Настроить группу',()=>editExit(role,'',false,true))):null,
            hint('При отказе защищённый трафик блокируется. Имя узла не подтверждает страну выхода.')));
        if(!ai)return [...cards,card(title('Транзитные узлы','router'),hint('Промежуточный VPS можно указать при добавлении или замене выхода.'),
            ...nodes.map(id=>row(id,'Используют '+Object.keys(d.via).filter(key=>d.via[key]===id).join(', '),writable()?action('Заменить',()=>editExit('transit',id)):null))),checker()];
        if(!groups.length&&writable())cards.push(card(title('Отдельная группа','ai'),hint('Для активации понадобятся ссылка на отдельный VPS, его внешний IP и список доменов.'),action('Настроить AItools',()=>editExit('ai'))));
        const rows=d.rules.filter(r=>r.phase==='priority');
        return [card(box('line',title('Приоритетный маршрут','ai'),badge(({enabled:'Разрешён',blocked:'Закрыт',unused:'Не задан'})[d.priority_gate]||'Неизвестно',d.priority_gate==='enabled'?'good':'warn')),
            hint('Приоритет выше общего пула и полного туннеля устройства. Блокировки и явные исключения проверяются раньше.')),
            ...cards,card(title('Списки AItools'),...rows.map(r=>row(r.list||r.id,kind[d.lists.find(x=>x.id===r.list)?.kind],badge(num(d.lists.find(x=>x.id===r.list)?.count||0)))),link('Все списки','lists')),
            info('Ограничения','Проверяется разрешённый IP. Фильтр стран и временное исключение пока недоступны. Блокировка новых запросов не завершает открытые TCP-сессии.')];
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
                const caption=targets.map(r=>phase[r.phase]+' → '+label(r)).join(' · ');
                if(filter.value&&!targets.some(r=>r.phase===filter.value))return;
                if(![v.id,v.list||'',caption].join(' ').toLowerCase().includes(search.value.trim().toLowerCase()))return;
                body.append(row((rules?(i+1)+'. ':'')+v.id,rules?(v.list||'Без списка')+' · '+phase[v.phase]:kind[v.kind]+' · '+(caption||'Без правила'),
                    box('actions',badge(rules?label(v):num(v.count),rules&&v.phase==='priority'?'violet':'blue'),
                        !rules&&writable()?action('Изменить',()=>editList(v)):null)));
            });
            counter.textContent=body.childElementCount+' из '+src.length;
            if(!body.childElementCount)body.append(hint('Совпадений нет.'));
        }
        search.oninput=filter.onchange=update;update();
        return [card(box('line',title(rules?'Порядок обработки':'Состав профиля',page),counter),
            hint(rules?'Срабатывает первое совпавшее правило. Остальные запросы идут напрямую.':'Количество записей после нормализации. Редактор загружает записи частями.'),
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
    function system(){
        const modules=[
            ['Mihomo',d.engine,'Движок'],['DNS и FakeIP','Управляемый клиент, системный DNS остаётся в OpenWrt','Ядро'],
            ['AmneziaWG и QoS','Входящие клиенты, конфиги, скорость и приоритет','Нужен адаптер'],
            ['ViVPN','Дополнительный выход со своей авторизацией','Плагин'],
            ['Telegram','Уведомления и разрешённые команды','Нужен адаптер'],
            ['Резервные копии','Профиль и совместимость с прежними списками','Через CLI']];
        return [card(title('Компоненты','system'),...modules.map(([n,sub,tag])=>row(n,sub,badge(tag)))),writable()?action('Настроить DNS',editDNS):null,info('Системные настройки','WAN, локальная сеть и доступ администратора остаются в OpenWrt. Просмотр панели не меняет параметры сети.'),link('Открыть мастер','setup')];
    }
    function health(){
        const exportFile=()=>{
            const fields=['core','engine','revision','plan_revision','aligned','guard_present','runtime_healthy','capture_present','boot_protection_valid','observation_valid','engine_ready','wan_up','fw4_present','pending','priority_gate','cache_identity_valid','conflicts'];
            const report=Object.fromEntries(fields.map(k=>[k,d[k]]));
            report.observed=last.toISOString();
            const a=el('a');a.download='warren-status.json';a.href=URL.createObjectURL(new Blob([JSON.stringify(report,null,2)],{type:'application/json'}));
            a.click();setTimeout(()=>URL.revokeObjectURL(a.href),5000);
        };
        return [card(box('line',title('Проверки маршрутизатора','health'),btn('Скачать отчёт',exportFile,'secondary','down')),...tests().map(([a,b,c])=>row(a,c,state(b)))),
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
        case 'exits':case 'ai':return groups(page==='ai');
        case 'lists':case 'rules':return catalog(page==='rules');
        case 'setup':return setup();
        case 'users':return [card(title('Под управлением Warren','users'),...d.managed_sources.map(x=>row(x,d.interfaces.join(', '),badge('IPv4','blue'))),hint('Область из профиля. Подключение устройства сейчас не проверяется.')),
            info('Клиенты AmneziaWG','Отдельный модуль для QR-кодов, отзыва доступа и ограничений QoS ещё не подключён к панели.'),link('Состав системы','system')];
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
        main.append(card(title('NanoPi R5S','router'),row('OpenWrt 25.12.7','LuCI и rpcd',badge('Панель доступна','good')),
            row('Свободно на диске','Для установки нужно 128 МиБ',badge(space,d.free_kb>=131072?'good':'warn')),
            row('Пакеты OpenWrt','ip-full и kmod-nft-tproxy',badge('Через apk')),
            row('Warren Core и Mihomo','Сжатый комплект хранится на роутере',badge('В комплекте','blue'))));
        if(d.next!=='expand'&&d.next!=='install'){
            main.append(card(title('Проверьте раздел eMMC','warn'),hint('Размер или состояние диска не позволяют продолжить автоматически. Изменение разметки заблокировано.')));
            return;
        }
        if(retry)main.append(box('alert',d.status==='interrupted'?'Предыдущий шаг прервался. Сверьте состояние перед повтором.':'Шаг не завершён. Проверьте WAN, время роутера, доступ к apk и свободное место.'));
        const panel=card(title(expanding?'Расширить раздел eMMC':'Установить компоненты','system'),
            hint(expanding?'Warren загрузит утилиты разметки, расширит корневой раздел и файловую систему ext4. Это изменение диска. Сохраните резервную копию заранее.':'Понадобится интернет на WAN. Warren установит системные пакеты, проверит комплект и откроет создание профиля. Маршрутизация останется выключенной.'));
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


    function render(){
        clearTimeout(portalTimer);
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
        nav.append(box('foot',icon('router'),box('',el('b','','NanoPi R5S'),text('OpenWrt 25.12.7','small'))));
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
            text('Ревизия '+d.revision+'  ·  Снимок в '+last.toLocaleTimeString('ru-RU'),'small')),update);
        const main=el('main','',heading);
        if(api.preview)main.append(box('demo',text('ДЕМОНСТРАЦИЯ · учебные данные'),btn('Мастер установки',()=>go('setup'),'link','setup')));
        if(!ok && page!=='health'&&page!=='setup')main.append(btn(d.setup?'Профиль подготовлен. Перейти к первому запуску':'Проверить состояние и ограничения',()=>go(d.setup?'setup':'health'),'alert','warn'));
        if(error){main.append(box('alert',error));error='';}
        if(api.needTLS)main.append(box('alert','Для настройки откройте LuCI по HTTPS.'));
        if(d.fresh){
            app.append(nav,main);
            if(writable())firstProfile();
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
        while(next?.schema===1&&next.revision===revision&&next.enabled&&next.aligned&&!next.plan_error&&!ready(next)){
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
    async function refresh(start=false,afterApply=false){
        if(busy)return;busy=true;const id=++request;
        app.inert=true;app.setAttribute('aria-busy','true');
        try{
            let next;
            if(start){
                app.querySelector('main').replaceChildren(box('alert','Проверяю DNS, выход и автозапуск…'));
                next=await api.start(d.sequence);
                if(next?.job){await waitJob(next.job);next=await api.overview();}
            }else next=await api.overview();
            if((start||afterApply)&&!error)next=await settle(next);
            if(next?.schema!==1||id!==request)throw Error();
            if(!d)error='';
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
