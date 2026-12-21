return view.extend({
    handleSave: null, handleSaveApply: null, handleReset: null,
    render: function() {
        var host = document.createElement('div');
        var call = function(method, params) {
            return rpc.declare({object:'warren2', method:method, params:params, reject:true});
        };
        var write=L.hasViewPermission() && location.protocol==='https:';
        mountWarren(host, {
            expand: write ? call('expand',['confirm']) : null,
            install: write ? call('install',['confirm']) : null,
            needTLS: L.hasViewPermission() && !write,
            prepare: write ? call('prepare',['payload']) : null,
            progress: write ? call('progress',['token']) : null,
            commit: write ? call('commit',['payload','token']) : null,
            entries: write ? call('entries',['sequence','id','offset']) : null,
            css: L.resource('view/warren2.css'),
            overview: call('overview', []),
            explain: call('explain', ['domain','ip']),
            start: write ? call('start', ['sequence']) : null
        });
        return host;
    }
});
