// Optional local browser test. Uses only the offline preview, no router or credentials.
'use strict';
const {chromium} = require('playwright-core');
const assert = require('node:assert/strict');
const path = require('node:path');
const {pathToFileURL} = require('node:url');
const fs = require('node:fs');

(async () => {
    const browser = await chromium.launch({ channel: 'chrome', headless: true });
    try {
        const page = await browser.newPage();
        const errors = [];
        page.on('pageerror', e => errors.push(e.message));
        page.setDefaultTimeout(5000);
        const dir = path.resolve(__dirname, '../../luci-app-warren2');
        const url = pathToFileURL(path.join(dir, 'preview.html')).href;
        const folder = path.resolve(__dirname, '../../.warren-dev/ui-preview');
        fs.mkdirSync(folder, { recursive: true });
        for (const width of [1320, 390, 820]) {
            await page.setViewportSize({width, height: 940});
            await page.goto(url);
            await page.waitForSelector('main');
            await page.waitForFunction(() => document.querySelector('#panel').shadowRoot.querySelector('link').sheet !== null);
            await page.waitForTimeout(320);
            await page.screenshot({path: path.join(folder, 'preview'+width+'.png'), fullPage:true});
            await page.locator('input').first().fill('chatgpt.com');
            await page.locator('.probe button').click();
            assert.match(await page.locator('.answer').innerText(), /AItools/);
            const buttons = page.locator('nav button');
            assert.equal(await buttons.count(), 12);
            for (let i = 0; i < await buttons.count(); i++) {
                await buttons.nth(i).click();
                assert.ok(await page.locator('main').evaluate(x => x.scrollWidth <= x.clientWidth+2),
                    'overflow on page '+i+' at '+width);
            }
            await page.getByRole('button',{name:'Списки',exact:true}).click();
            await page.locator('.filters input').fill('voice');
            assert.equal(await page.locator('.catalog .row').count(), 1);
        }
        // Retention must remain an explicit, confirmed change on existing devices.
        for (const width of [390, 1260]) {
            await page.setViewportSize({width, height:900});
            await page.reload();
            const click=name=>page.getByRole('button',{name,exact:true}).first().click();
            await click('Система');
            await click('Копии и восстановление');
            const delay=page.getByLabel('Пауза после последней правки, мин');
            await delay.fill('0');
            await click('Сохранить расписание и хранение');
            assert.equal(await page.getByRole('button',{name:'Подтвердить'}).count(),0);
            await delay.fill('30');
            await page.getByLabel('Удалять старые версии после полной копии').uncheck();
            await click('Сохранить расписание и хранение');
            assert.equal(await page.evaluate(()=>demoServices.backup.policy.delay),15);
            await click('Подтвердить');
            await delay.waitFor();
            assert.equal(await delay.inputValue(),'30');
            assert.equal(await page.getByLabel('Удалять старые версии после полной копии').isChecked(),false);
            assert.ok(await page.locator('main').evaluate(x=>x.scrollWidth<=x.clientWidth+2),'backup overflow '+width);
        }
        // Exercise the real renderer with separate transport outcomes. A stale
        // form or an unconfirmed result must never resubmit its mutation.
        for (const mode of ['stale_state','stale_review','newer','confirmed','lost']) {
            await page.goto('about:blank');
            await page.goto(url);
            await page.waitForSelector('main');
            await page.evaluate(mode=>{
                const host=document.createElement('div');
                document.getElementById('panel').replaceWith(host);
                window.writes=0;
                mountWarren(host,{
                    css:'panel.css',overview:async()=>({...model,editable:true}),
                    prepare:async payload=>mode==='stale_state'?{code:mode}:previewPlan(payload),
                    entries:async()=>({}),
                    commit:async()=>{
                        window.writes++;
                        if(mode==='lost')throw Error();
                        if(mode==='stale_review')return {code:mode};
                        model=pending.next;
                        if(mode==='newer')model.plan_revision=model.revision+=1;
                        return {job:'test'};
                    },
                    progress:async()=>({result:'done'})
                });
            },mode);
            const click=name=>page.getByRole('button',{name,exact:true}).click();
            await click('Списки');
            await click('Создать список');
            await page.getByLabel('Имя списка').fill('test-list');
            await page.locator('textarea').fill('extra.example.org');
            await click('Проверить изменения');
            if(mode!=='stale_state')await click('Применить и проверить');
            if(mode.startsWith('stale_')){
                await page.getByText(/Правки не применены/).waitFor();
                if(mode==='stale_review'){
                    assert.ok(await page.getByText('Применить и проверить',{exact:true}).isDisabled());
                    await click('Назад');
                    assert.equal(await page.locator('textarea').inputValue(),'extra.example.org');
                }else await click('Загрузить актуальный профиль');
            }else if(mode==='lost'){
                await click('Обновить состояние');
            }else if(mode==='newer')await page.getByText(/Не удалось подтвердить активацию/).waitFor();
            else await page.getByText('Изменения применены. Активна ревизия 26.').waitFor();
            assert.equal(await page.locator('.applied').count(),mode==='confirmed'?1:0);
            assert.equal(await page.evaluate(()=>window.writes),mode==='stale_state'?0:1);
        }
        console.log('PASS: LuCI проверяет активную ревизию и не повторяет запись после сбоя или конфликта');
        for (const scenario of ['ai', 'wan', 'setup']) {
            await page.goto('about:blank');
            await page.goto(url+'#'+scenario);
            await page.waitForSelector('main');
            if (scenario !== 'setup') {
                assert.equal(await page.locator('.head .good').count(), 0);
                assert.ok((await page.locator('.map').innerText()).includes(scenario==='ai'?'Заблокировано':'WAN недоступен'));
            }
        }
        for (let i=0; i<3; i++) await page.getByText('Дальше',{exact:true}).click();
        const start = page.getByText('Включить и проверить');
        assert.ok(await start.isDisabled());
        await page.locator('[type=checkbox]').check();
        await start.click();
        await page.waitForSelector('.map');
        // An idle Cisco plugin keeps corporate access closed. Completing a
        // successful start must not wait 45 seconds or report all gates open.
        await page.reload();
        await page.waitForSelector('main');
        await page.evaluate(() => {
            model.groups = [...model.groups, {id:'corporate',mode:'vivpn',members:[]}];
            model.group_gates = {corporate:'blocked'};
        });
        for (let i=0; i<3; i++) await page.getByText('Дальше',{exact:true}).click();
        await page.locator('[type=checkbox]').check();
        await start.click();
        await page.waitForSelector('.map');
        await page.getByText(/ViVPN недоступен.*закрыт/).waitFor();
        assert.equal(await page.locator('.head .good').count(), 0);
        for (const width of [1260,390]) {
            await page.setViewportSize({width,height:920});
            await page.goto('about:blank');
            await page.goto(url+'#wizard');
            const click=label=>page.getByRole('button',{name:label,exact:true}).click();
            const fill=(name,value)=>page.getByLabel(name).first().fill(value);
            const fits=async()=>assert.ok(await page.locator('main').evaluate(x=>x.scrollWidth<=x.clientWidth+2));
            const mode=page.getByLabel('Режим маршрутизации');
            await mode.selectOption('single');
            assert.ok(await page.getByRole('checkbox',{name:'Вся сеть'}).isChecked());
            assert.ok(await page.getByLabel('IPv4 клиента').isDisabled());
            await mode.selectOption('split');
            assert.ok(await page.getByLabel('IPv4 клиента').isEnabled());
            await mode.selectOption('single');
            await click('Дальше');
            assert.equal(await page.getByLabel('Ссылка AItools').count(),0);
            await fill('Ссылка VLESS Reality','пример');
            await fill('Разрешённые IPv4','203.0.113.25');
            await click('Дальше');
            assert.equal(await page.locator('input:checked').count(),4);
            await page.getByLabel('Cloudflare').uncheck();
            await fill('IPv4 / CIDR напрямую','192.0.2.1/32');
            await fits();
            await click('Проверить изменения');
            await page.getByText('Один выход · вся сеть по спискам',{exact:true}).waitFor();
            await fits();
            await click('Сохранить профиль');
            await page.waitForFunction(()=>model.feeds?.length===3);
            assert.deepEqual(await page.evaluate(()=>model.feeds.map(x=>x.id)),['inside','meta','telegram']);
            for(let i=0;i<3;i++)await click('Дальше');
            await page.locator('[type=checkbox]').check();
            await click('Включить и проверить');
            await page.waitForSelector('.map');
            await click('Диагностика');
            await click('Проверить DNS для сайтов');
            await page.getByText(/Получен публичный IPv4/).waitFor();
            await page.getByText(/На новое имя получен ожидаемый ответ DNS/).waitFor();
            await page.evaluate(()=>{model.testFreshDNS=false;});
            await click('Проверить DNS для сайтов');
            await page.getByText(/Ответ на новое имя не подтверждён.*IPv4 мог сохраниться в кэше/).waitFor();
            await page.evaluate(()=>{model.group_gates.general='blocked';});
            await click('Обновить');
            await page.getByText(/Общий выход закрыт до проверки/).waitFor();
            await page.evaluate(()=>{model.dns_ready=false;model.runtime_healthy=false;});
            await click('Обновить');
            await page.getByText(/Локальный DNS Mihomo не ответил/).waitFor();
            await page.evaluate(()=>{model.wan_up=false;});
            await click('Обновить');
            await page.getByText(/WAN недоступен/).first().waitFor();
            await click('Обзор');
            assert.equal(await page.locator('.map').getByText('WAN недоступен').count(),2);
            await click('Группы');
            assert.equal(await page.locator('.group-grid').getByText('Разрешено').count(),0);
            await page.goto('about:blank');
            await page.goto(url+'#wizard');
            await fill('IPv4 клиента','192.0.2.42');
            await fill('DNS для запросов','https://9.9.9.9/dns-query');
            await fits();
            await page.screenshot({path:path.join(folder,'wizard'+width+'.png'),fullPage:true});
            await click('Дальше');
            await fill('Ссылка VLESS Reality','пример');
            await fill('Разрешённые IPv4','203.0.113.25');
            await page.locator('input[type=checkbox]').check();
            await fill('Ссылка AItools','пример');
            await fill('Разрешённые IPv4 AItools','203.0.113.26');
            await fits();
            await click('Дальше');
            await fill('Через общий выход','example.net');
            await click('Проверить изменения');
            await fits();
            await click('Назад');
            assert.equal(await page.getByLabel('Через общий выход').inputValue(),'example.net');
            await click('Проверить изменения');
            await click('Сохранить профиль');
            for(let i=0;i<3;i++)await click('Дальше');
            await page.locator('[type=checkbox]').check();
            await click('Включить и проверить');
            await page.waitForSelector('.map');
            await click('Система');
            await click('Настроить DNS');
            assert.equal(await page.getByLabel('DNS для запросов').inputValue(),'https://9.9.9.9/dns-query');
            await fill('DNS для запросов','');
            await click('Проверить изменения');
            await click('Применить и проверить');
            await click('Списки');
            await click('Создать список');
            await fill('Имя списка','extra');
            await page.locator('textarea').fill('new.example.org');
            await click('Проверить изменения');
            await click('Применить и проверить');
            await page.locator('.row').filter({hasText:'extra'}).getByText('Изменить').click();
            await page.locator('.entries').getByText('new.example.org').waitFor();
            await page.locator('textarea').fill('second.example.org');
            await click('Проверить изменения');
            await click('Применить и проверить');
            assert.match(await page.locator('.row').filter({hasText:'extra'}).innerText(),/2/);
            await click('Подключить подписку');
            assert.equal(await page.getByLabel('Проверять обновления').inputValue(),'168');
            await page.getByLabel('Список или формат файла').selectOption('meta');
            assert.equal(await page.getByLabel('Имя подписки').inputValue(),'meta');
            await fits();
            await click('Проверить изменения');
            await page.getByText('+2 / −0',{exact:true}).waitFor();
            await click('Применить и проверить');
            await page.getByText('meta-ip',{exact:true}).waitFor();
            await click('Управлять');
            assert.equal(await page.getByLabel('Проверять обновления').inputValue(),'168');
            await page.getByLabel('Проверять обновления').selectOption('0');
            await click('Проверить изменения');
            await click('Применить и проверить');
            await page.getByText(/Вручную · 2 записей/).waitFor();
            await page.locator('.row').filter({hasText:'meta-ip'}).getByText('Открыть').click();
            await page.getByLabel('Назначить группе').selectOption('priority');
            await click('Проверить изменения');
            await click('Применить и проверить');
            assert.match(await page.locator('.row').filter({hasText:'meta-ip'}).innerText(),/AItools/);
            await click('Маршрут');
            const allParts=page.getByLabel('Все части');
            assert.equal(await allParts.isChecked(),false);
            await allParts.check();
            await page.getByLabel('Новая группа').selectOption('general');
            await click('Проверить изменения');
            await click('Применить и проверить');
            const openMeta=async()=>page.locator('.row').filter({has:page.getByText('meta',{exact:true})}).getByText('Открыть').click();
            await openMeta();
            await page.getByPlaceholder('Поиск по всем записям').fill('demo');
            await click('Найти');
            await page.getByLabel('demo.example.org').check();
            await fill('Имя выборки','my-meta');
            await page.getByLabel('Группа для выборки').selectOption('aitools');
            await click('Проверить изменения');
            await page.getByText('Маршруты до и после').waitFor();
            await page.getByText('Разные маршруты',{exact:true}).waitFor();
            await fits();
            await click('Применить и проверить');
            await page.locator('.row').filter({hasText:'my-meta'}).getByText('Изменить').click();
            await page.getByLabel('Пересечение со списком').selectOption('meta');
            await page.locator('.entries').getByText('demo.example.org').waitFor();
            await fits();
            await page.getByLabel('Пересечение со списком').selectOption('');
            await page.getByLabel('demo.example.org').check();
            await click('Проверить изменения');
            await click('Применить и проверить');
            assert.equal(await page.getByText('my-meta',{exact:true}).count(),0);
            await click('Правила');
            await page.locator('.row').filter({hasText:'meta-ip'}).getByText('Выше').click();
            await click('Проверить изменения');
            await page.getByText('Новый порядок').waitFor();
            await click('Применить и проверить');
            await click('AItools');
            await page.getByText(/закрывает активные TCP- и UDP-сессии AItools/).waitFor();
            await click('Правила');
            await click('Изменить режим клиента');
            const warning=page.getByText(/клиент сохранил реальный IP/);
            await warning.waitFor();
            await fits();
            await click('Проверить изменения');
            await warning.waitFor();
            await click('Назад');
            await fits();
            await click('Выходы');
            await click('Добавить выход');
            await fill('Имя выхода','second');
            await fill('Ссылка VLESS Reality','пример');
            await fill('Разрешённые IPv4 всей группы','203.0.113.25, 203.0.113.30');
            await click('Проверить изменения');
            await click('Применить и проверить');
            await page.getByText('second',{exact:true}).waitFor();
            await click('Настроить группу');
            await page.locator('select').first().selectOption('urltest');
            assert.equal(await page.getByLabel('Интервал проверки').inputValue(),'180');
            await fill('Тайм-аут','99');
            await click('Проверить изменения');
            await page.getByText('Проверьте интервал и тайм-аут.').waitFor();
            await fill('Тайм-аут','4000');
            await click('Проверить изменения');
            await click('Применить и проверить');
            await page.getByText('Автовыбор',{exact:true}).waitFor();
            await click('Настроить группу');
            assert.equal(await page.getByLabel('Тайм-аут').inputValue(),'4000');
            await click('Отмена');
            await click('Добавить в каталог');
            await fill('Имя выхода','free-de');
            await fill('Ссылка VLESS Reality','пример');
            await click('Проверить изменения');
            await click('Применить и проверить');
            await page.getByText('Свободен',{exact:true}).waitFor();
            await click('Группы');
            const generalPool=page.locator('section.card').filter({hasText:'Общий пул'}).filter({hasText:'Изменить группу'}).first();
            await generalPool.getByText('Изменить группу').click();
            await page.getByLabel('Выбор выхода').selectOption('latency');
            await page.getByText(/Рейтинг обновляется/).waitFor();
            await page.getByLabel('Выбор выхода').selectOption('priority');
            await click('Ниже');
            await page.getByText('1. second',{exact:true}).waitFor();
            await fits();
            await click('Проверить изменения');
            await click('Применить и проверить');
            await generalPool.getByText('Проверки резерва').click();
            await page.getByText('Выход активен с').waitFor();
            await click('Отмена');
            await click('Создать группу');
            const outlet=page.getByLabel('Выбор выхода');
            await outlet.selectOption('follow');
            await page.getByText(/совмест|текущий выход общего пула/).first().waitFor();
            assert.equal(await page.getByLabel('Допустимые IPv4 группы').count(),0);
            await fits();
            await outlet.selectOption('vivpn');
            await fill('Разрешённые клиенты','192.168.1.159');
            await fill('DNS Cisco','10.21.0.53');
            await fits();
            await outlet.selectOption('select');
            await fill('ID группы','video');
            await fill('Название группы','Видео');
            await page.getByLabel('free-de').check();
            await fill('Допустимые IPv4 группы','203.0.113.40');
            await fill('Разрешённые страны','ch, KZ');
            await page.getByLabel('Выбор выхода').selectOption('urltest');
            await page.getByLabel('Проверять также свободные').check();
            await page.getByLabel('extra · из группы').check();
            await fits();
            await click('Проверить изменения');
            await page.getByText('Общий пул → video').waitFor();
            await click('Применить и проверить');
            const video=page.locator('section.card').filter({hasText:'Видео'});
            await video.getByText('extra',{exact:true}).waitFor();
            await page.screenshot({path:path.join(folder,'groups'+width+'.png'),fullPage:true});
            await video.getByText('География выходов').click();
            await click('Разрешить временно');
            await page.getByLabel('Срок действия').selectOption('15');
            await click('Подтвердить исключение');
            await page.getByText('Исключение выдано',{exact:true}).waitFor();
            await page.getByText('Отозвать сейчас').waitFor();
            await fits();
            await page.screenshot({path:path.join(folder,'geo'+width+'.png'),fullPage:true});
            await click('Отозвать сейчас');
            await click('Подтвердить отзыв');
            await page.getByText('Исключение отозвано',{exact:true}).waitFor();
            await page.getByText('Разрешить временно').waitFor();
            await click('Отмена');
            await video.getByText('Изменить группу').click();
            assert.equal(await page.getByLabel('Разрешённые страны').inputValue(),'CH, KZ');
            assert.equal(await page.getByLabel('Допустимые IPv4 группы').inputValue(),'203.0.113.40');
            await click('Отмена');
            await click('Удалить группу');
            await click('Проверить изменения');
            await click('Применить и проверить');
            assert.equal(await video.count(),0);
            await fits();
        }
        for(const width of [1260,390]){
            await page.setViewportSize({width,height:940});
            await page.goto('about:blank');
            await page.goto(url+'#paths');
            const click=name=>page.getByRole('button',{name,exact:true}).first().click();
            await click('Группы');
            await click('Изменить группу');
            assert.equal(await page.getByLabel('Выбор выхода').inputValue(),'paths');
            const ips=page.getByLabel('Внешний IPv4 VPS');
            assert.equal(await ips.nth(3).inputValue(),'203.0.113.27');
            await click('Ниже');
            await page.getByText('1. berlin-reverse',{exact:true}).waitFor();
            await page.getByLabel('Возвращаться на более').check();
            assert.ok(await page.locator('main').evaluate(x=>x.scrollWidth<=x.clientWidth+2));
            await page.screenshot({path:path.join(folder,'paths'+width+'.png'),fullPage:true});
            await click('Проверить изменения');
            await page.getByText('Автовозврат',{exact:true}).waitFor();
            await click('Применить и проверить');
            await click('Изменить группу');
            assert.equal(await page.getByLabel('Способ подключения').first().inputValue(),'reverse');
            assert.equal(await ips.first().inputValue(),'203.0.113.25');
            assert.ok(await page.getByLabel('Возвращаться на более').isChecked());
            await ips.first().fill('192.0.2.8');
            await click('Проверить изменения');
            await page.getByText(/Укажите способ подключения и допустимый/).waitFor();
            await click('Отмена');
        }
        for(const width of [390,1260]){
            await page.setViewportSize({width,height:940});
            await page.goto('about:blank');
            await page.goto(url+'#paths');
            const click=name=>page.getByRole('button',{name,exact:true}).first().click();
            await click('VPS и службы');
            await click('Сменить ключи и SNI');
            await page.getByLabel('Новое имя SNI').fill('other.warren.test');
            await click('Проверить план');
            await page.getByText('other.warren.test',{exact:true}).waitFor();
            await click('Подтвердить действие');
            await page.getByText('План готов',{exact:true}).waitFor();
            assert.ok(await page.locator('main').evaluate(x=>x.scrollWidth<=x.clientWidth+2));
            await page.evaluate(()=>{demoServices.modules.awg_firewall_ready=false;});
            await click('Устройства и AWG');
            await page.getByText(/Не найдены цепочки firewall для AWG/).waitFor();
            await page.evaluate(()=>{demoServices.modules.awg_firewall_ready=true;});
            await click('Обновить');
            await page.getByText(/Не найдены цепочки firewall для AWG/).waitFor({state:'hidden'});
            const rights=page.getByRole('button',{name:'Права устройства',exact:true});
            await rights.first().click();
            await page.locator('main select').first().selectOption('custom');
            await page.getByLabel(/Общий пул · весь/).check();
            await page.getByLabel(/Exclude · прямые/).uncheck();
            await page.getByText(/без фильтра стран AItools/).waitFor();
            await click('Проверить изменения');
            await click('Применить и проверить');
            await rights.first().click();
            assert.equal(await page.getByLabel(/Exclude · прямые/).isChecked(),false);
            assert.equal(await page.getByLabel(/Общий пул · весь/).isChecked(),true);
            await click('Отмена');
            await rights.nth(1).click();
            await page.locator('main select').first().selectOption('custom');
            await page.getByLabel('AItools',{exact:true}).check();
            assert.equal(await page.getByLabel(/Exclude · прямые/).isChecked(),false);
            await click('Проверить изменения');
            await click('Применить и проверить');
            await rights.nth(1).click();
            assert.equal(await page.getByLabel('AItools',{exact:true}).isChecked(),true);
            assert.equal(await page.getByLabel(/Общий пул · весь/).isChecked(),false);
            assert.ok(await page.locator('main').evaluate(x=>x.scrollWidth<=x.clientWidth+2));
            await page.locator('main select').first().selectOption('reset');
            await click('Проверить изменения');
            await click('Применить и проверить');
            await click('Включить очереди');
            await click('Проверить план');
            await page.getByText(/tc-full, kmod-sched-core/).waitFor();
            await click('Подтвердить действие');
            await page.getByText(/Очереди включены/).waitFor();
            await click('Изменить профиль QoS');
            await page.locator('main select').selectOption('limit_1mbit');
            await click('Проверить план');
            await click('Подтвердить действие');
            await page.getByText('Лимит 1 Мбит/с',{exact:true}).waitFor();
            await page.getByText(/HTB \+ FQ-CoDel/).waitFor();
            assert.ok(await page.locator('main').evaluate(x=>x.scrollWidth<=x.clientWidth+2));
            await page.screenshot({path:path.join(folder,'queues'+width+'.png'),fullPage:true});
            await click('Вернуть лимиты nft');
            await click('Проверить план');
            await click('Подтвердить действие');
            await page.getByText(/Лимиты nft ·/).waitFor();
            await page.getByText('Лимит 1 Мбит/с',{exact:true}).waitFor();
            await click('Маршрутизация');
            await page.locator('main select').first().selectOption('listed');
            await click('Добавить сеть');
            await page.getByPlaceholder('IPv4/маска').fill('8.8.8.8/32');
            await click('Проверить план');
            await page.getByText('8.8.8.8/32',{exact:true}).waitFor();
            await click('Подтвердить действие');
            await page.getByText(/Только по спискам · Сетевых исключений: 1/).waitFor();
            await click('Маршрутизация');
            assert.equal(await page.getByPlaceholder('IPv4/маска').inputValue(),'8.8.8.8/32');
            assert.ok(await page.locator('main').evaluate(x=>x.scrollWidth<=x.clientWidth+2));
        }
        console.log('PASS: права LAN и AWG, сброс, смена SNI и профиль AWG на двух ширинах');
        console.log('PASS: приоритет Reverse, автовозврат, проверка IP и повторное открытие');
        for(const result of ['failed','disconnected','done']){
            await page.evaluate(result=>{
                window.attempts=0;window.reads=0;
                const target=document.createElement('div');
                document.body.replaceChildren(target);
                const snapshot={...demo,setup:true,enabled:false,revision:1,plan_revision:1,aligned:false};
                mountWarren(target,{css:'panel.css',overview:async()=>attempts&&result==='done'?
                    (++window.reads===1?{...demo,capture_present:false,priority_gate:'blocked'}:demo):snapshot,
                    start:async()=>{window.attempts++;return {job:'test'};},
                    progress:async()=>{if(result==='disconnected')throw Error();return {result};}});
            },result);
            for(let i=0;i<3;i++)await page.getByText('Дальше',{exact:true}).click();
            await page.locator('input[type=checkbox]').check();
            await page.getByText('Включить и проверить').click();
            if(result==='done'){
                await page.getByText(/Ожидаю готовности/).waitFor();
                await page.waitForSelector('.map');
                assert.equal(await page.evaluate(()=>window.reads),2);
                assert.equal(await page.locator('.head .good').count(),1);
            }
            else if(result==='failed')await page.getByText(/Проверка не пройдена/).waitFor();
            else {
                await page.getByText(/Результат запуска неизвестен/).waitFor();
                await page.getByText('Повторить',{exact:true}).click();
                await page.waitForSelector('main');
            }
            assert.equal(await page.evaluate(()=>window.attempts),1);
        }
        for(const width of [1260,390]){
            await page.setViewportSize({width,height:940});
            await page.goto('about:blank');
            await page.goto(process.argv[2]?pathToFileURL(path.resolve(process.argv[2])).href:url+'#portal');
            const resize=page.getByRole('button',{name:'Расширить и перезагрузить'});
            assert.ok(await resize.isDisabled());
            await page.waitForSelector('main');
            await page.screenshot({path:path.join(folder,'portal'+width+'.png'),fullPage:true});
            assert.ok(await page.locator('main').evaluate(x=>x.scrollWidth<=x.clientWidth+2));
            await page.locator('[type=checkbox]').check();
            await resize.click();
            await page.getByRole('button',{name:'Установить компоненты'}).click();
            await page.getByLabel('IPv4 клиента').waitFor();
            assert.equal(await page.locator('main').evaluate(x=>getComputedStyle(x).display),'flex');
        }
        assert.deepEqual(errors, []);
        console.log('PASS: пустой мастер, AItools, списки, выходы и автовыбор на двух ширинах');
        console.log('PASS: навигация, три ширины, поиск, отказы и первый запуск');
    } finally {
        await browser.close();
    }
})().catch(e => { console.error(e); process.exitCode=1; });
