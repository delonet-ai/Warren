return view.extend({
    handleSave: null, handleSaveApply: null, handleReset: null,
    render: function() {
        var host = document.createElement('div');
        var call = function(method, params) {
            return rpc.declare({object:'warren2', method:method, params:params, reject:true});
        };
        var write=L.hasViewPermission() && location.protocol==='https:';
        mountWarren(host, {
            services: call('services',[]),
            uploadBackup: write ? async function(file) {
                const body=new FormData();
                body.append('sessionid',rpc.getSessionID());
                body.append('filename','/tmp/warren-transfer/incoming');
                body.append('filedata',file);
                const res=await fetch(L.env.cgi_base+'/cgi-upload',{method:'POST',body});
                if(!res.ok||(await res.json()).size!==file.size)throw 'Не удалось загрузить комплект. Проверьте доступ и место в /tmp.';
            } : null,
            downloadBackup: write ? async function() {
                const body=new URLSearchParams({sessionid:rpc.getSessionID(),path:'/tmp/warren-transfer/outgoing',filename:'warren.wrb',mimetype:'application/octet-stream'});
                const res=await fetch(L.env.cgi_base+'/cgi-download',{method:'POST',body,cache:'no-store'});
                if(!res.ok)throw 'Не удалось скачать файл. Подготовьте его повторно.';
                return res.blob();
            } : null,
            vpnCredentials: write ? call('vpn_credentials',['payload']) : null,
            servicePlan: write ? call('service_plan',['payload']) : null,
            serviceRun: write ? call('service_run',['payload','token']) : null,
            expand: write ? call('expand',['confirm']) : null,
            install: write ? call('install',['confirm']) : null,
            needTLS: L.hasViewPermission() && !write,
            prepare: write ? call('prepare',['payload']) : null,
            progress: write ? call('progress',['token']) : null,
            commit: write ? call('commit',['payload','token']) : null,
            entries: write ? call('entries',['sequence','id','offset','filter','other']) : null,
            css: L.resource('view/warren2.css'),
            overview: call('overview', []),
            explain: call('explain', ['domain','ip']),
            start: write ? call('start', ['sequence']) : null
        });
        return host;
    }
});
