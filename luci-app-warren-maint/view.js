'use strict';
'require view';
'require rpc';
'require ui';
'require poll';

return view.extend({
    handleSave: null, handleReset: null, handleSaveApply: null,
    render: function() {
        const write = L.hasViewPermission() && location.protocol === 'https:';
        const call = async (method, hash) => {
            const fn = rpc.declare({object:'warren_maint', method:method, params:hash ? ['hash'] : [], reject:true});
            const r = await (hash ? fn(hash) : fn());
            if (!r || !r.OK) throw new Error(r && r.Error || 'Не получен ответ от роутера');
            return r;
        };
        const area = E('div', {'class':'cbi-section'});
        const info = E('p', {'role':'status'});
        const text = (s) => E('p', {}, [document.createTextNode(s)]);
        let busy=false, preview=null, pending=false;
        const button = (title, handler, cls) => E('button', {
            type:'button', 'class':'btn cbi-button '+(cls || 'cbi-button-action'),
            click:async (event) => {
                if (busy) return;
                busy=true;
                event.currentTarget.disabled=true;
                info.textContent='';
                try { await handler(); }
                catch (e) { info.textContent=e.message || 'Операция прервана'; preview=null; }
                finally { busy=false; await refresh(); }
            }
        },title);
        async function refresh() {
            if(busy) return;
            try {
                const r=await call('status');
                if(busy) return;
                const job=r.Release||{}, working=['checking','saving','installing'].includes(job.Phase);
                pending=!!r.Seconds||working;
                const content=[E('h3',{},'Warren '+r.Line+' · '+(r.Current || 'Исходная установка')),
                    text(r.Ready ? 'Проверка приложения пройдена.' : 'Приложение или служба отката пока не готовы.')];
                if(!write) content.push(text('Для изменений войдите через HTTPS с правами администратора.'));
                if(r.Seconds) {
                    preview=null;
                    content.push(text((r.Guard?'Страховка · ':'Пробная сборка ')+r.Trial+'. До автоматического отката около '+r.Seconds+' с.'),
                        text(r.Guard?'В другой вкладке сохраните и примените изменения только в Podkop. Проверьте доступ из внешней сети. Без подтверждения восстановится /etc/config/podkop и перезапустится служба.':'Откройте LuCI в новой сессии, чтобы применились обновлённые права. Проверьте доступ к Warren, DNS и интернету из LAN. Подтвердите только после проверки.'));
                    if(write && r.Ready) content.push(button('Подтвердить работу',async()=>{
                        await call('confirm',r.Hash);
                        info.textContent=r.Guard?'Настройки подтверждены.':'Сборка подтверждена.';
                    },'cbi-button-positive'));
                    if(write) content.push(button(r.Guard?'Вернуть настройки Podkop':'Вернуть предыдущую сборку',async()=>{
                        await call('rollback',r.Hash);
                        info.textContent='Восстановлены предыдущие файлы.';
                    },'cbi-button-negative'));
                } else if(write && r.Ready) {
                    if(r.Line===2 && r.Release && !preview) {
                        content.push(E('h4',{},'GitHub Releases · Warren 2'),
                            text('Поиск загрузит последний пакет канала. Установка начнётся только после подтверждения. Beta содержит предварительные версии.'));
                        if(!working) {
                            for(const [channel,label] of [['stable','Stable'],['beta','Beta']]) {
                                content.push(button('Проверить '+label,async()=>{await call(channel);}));
                            }
                        }
                        if(job.Phase) content.push(text((job.Channel==='file'?'Файл':job.Channel==='beta'?'Beta':'Stable')+' · '+(job.Message||'Загружаем и проверяем выпуск…')));
                        if(job.Archive) content.push(text('Копия до обновления · '+job.Archive));
                        if(job.Versions?.length) {
                            const latest=job.Versions[0];
                            content.push(text(latest.Tag+' · '+(latest.Size/1048576).toFixed(1)+' МиБ'),
                                text(latest.Notes||'Описание выпуска отсутствует.'));
                            if(job.Phase==='ready') content.push(
                                text('Перед установкой Warren создаст зашифрованную копию. Настройте локальное хранилище в разделе «Копии и восстановление».'),
                                button('Установить '+latest.Tag,async()=>{
                                    if(window.confirm('Установить проверенный выпуск '+latest.Tag+'? Подтвердите работу в течение 5 минут, иначе Warren вернёт прежнюю версию.')) await call('upgrade',job.Hash);
                                },'cbi-button-apply'));
                            if(job.Versions.length>1) content.push(E('details',{},[E('summary',{},'Ранее в этом канале'),
                                ...job.Versions.slice(1).map(v=>text(v.Tag+' · '+v.Notes))]));
                        }
                    }
                    if(r.CanProtect && !preview) {
                        content.push(text('Перед изменением Podkop можно сохранить его конфигурацию на 5 минут. Не меняйте одновременно WAN, LAN, пакеты или файлы списков.'),
                            button('Защитить настройки Podkop на 5 минут',async()=>{
                                if(window.confirm('После запуска изменяйте только Podkop. Без подтверждения роутер вернёт исходный конфиг и перезапустит Podkop. Продолжить?')) await call('protect');
                            }));
                    }
                    if(preview) {
                        const v=preview;
                        content.push(text('Подпись проверена. '+v.Trial+' · файлов в пакете '+v.Count),
                            text('SHA-256 · '+v.Hash.match(/.{1,16}/g).join(' ')),
                            text('Остановите другие операции Warren. После запуска будет 5 минут для подтверждения.'),
                            r.Release ? button('Создать копию и установить',async()=>{
                                preview=null;
                                await call('upgrade-file',v.Hash);
                            },'cbi-button-apply') : text('Сохраните настройки отдельно.'),

                            button(r.Release?'Установить без копии профиля':'Установить на пробу',async()=>{
                                if(r.Release && !window.confirm('Продолжить без новой копии профиля? Автооткат приложения останется включён.'))return;
                                preview=null;
                                await call('apply',v.Hash);
                            },'cbi-button-apply'));
                    }
                    if(!working)content.push(button('Загрузить пакет Warren',async()=>{
                        preview=null;
                        await ui.uploadFile('/tmp/warren-maint/candidate');
                        preview=await call('inspect');
                    }));
                }
                content.push(button('Проверить состояние',async()=>{}));
                area.replaceChildren(...content);
            } catch(e) { info.textContent='Не удалось проверить состояние. Повторите вход. Без подтверждения выполнится откат.'; }
        }
        poll.add(async()=>{ if(pending && !busy) await refresh(); },5);
        return refresh().then(()=>E('div',{},[E('h2',{},'Обновления Warren'),
            text('Устанавливается только приложение текущего поколения. OpenWrt, сетевые настройки и движок остаются прежними.'),
            info,area]));
    }
});
