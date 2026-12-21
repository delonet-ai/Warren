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
            assert.equal(await buttons.count(), 10);
            for (let i = 0; i < await buttons.count(); i++) {
                await buttons.nth(i).click();
                assert.ok(await page.locator('main').evaluate(x => x.scrollWidth <= x.clientWidth+2),
                    'overflow on page '+i+' at '+width);
            }
            await buttons.nth(4).click();
            await page.locator('.filters input').fill('voice');
            assert.equal(await page.locator('.catalog .row').count(), 1);
        }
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
        for (const width of [1260,390]) {
            await page.setViewportSize({width,height:920});
            await page.goto('about:blank');
            await page.goto(url+'#wizard');
            const click=label=>page.getByRole('button',{name:label,exact:true}).click();
            const fill=(name,value)=>page.getByLabel(name).first().fill(value);
            const fits=async()=>assert.ok(await page.locator('main').evaluate(x=>x.scrollWidth<=x.clientWidth+2));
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
            await fits();
        }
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
