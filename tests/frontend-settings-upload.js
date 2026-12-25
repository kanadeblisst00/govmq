const fs = require('fs'), vm = require('vm'), assert = require('assert/strict');
const source = fs.readFileSync('public/admin/setting.html', 'utf8').match(/<script>\s*([\s\S]*?)<\/script>/)[1];
function page() {
    let upload, sequence = 0;
    const requests = [], messages = [], alerts = [], active = new Set(), data = new Map();
    const field = {data(key, value) { if (arguments.length === 2) { data.set(key, value); return field; } return data.get(key); }, attr() {return field;}, removeAttr() {}, val() {}};
    const $ = () => field;
    $.post = (url, payload, done) => {
        const request = {url, done: done || payload, failure() {}, final() {}};
        requests.push(request);
        return {fail(callback) { request.failure = callback; return this; }, always(callback) {request.final = callback; return this;}};
    };
    const context = {$, layui: {use(_modules, run) {run();}, form: {render() {}}, upload: {render(config) {upload = config;}}},
        layer: {msg(text, options) {const id = ++sequence; messages.push(text); if (options?.time === 0) active.add(id); return id;}, close(id) {active.delete(id);}, alert(text) {alerts.push(text);}},
        qrcode: {decode() {context.qrcode.callback('');}}, URL: {createObjectURL() {return 'blob:fixture';}, revokeObjectURL() {}}, govmqEscapeHtml: String, govmqCsrfHeaders() {return {};}};
    context.window = context;
    vm.runInNewContext(fs.readFileSync('public/js/qr-upload.js', 'utf8'), context);
    vm.runInNewContext(source, context);
    upload.choose({preview(run) {run(0, {}, 'data:image/png;base64,AA==');}});
    const request = requests.find(r => r.url === 'admin/qr/decode');
    assert.ok(request, '浏览器识别失败后调用服务端识别');
    return {active, messages, alerts, data, requests, context, upload, complete(response, networkFailure = false) {
        try { if (networkFailure) request.failure(); else request.done(response); } finally {request.final();}
    }};
}
for (const response of [{code: -1, msg: '识别失败', data: ''}, JSON.stringify({code: -1, data: ''}), null, 'invalid JSON', {code: 1, data: ''}]) {
    const p = page();
    assert.doesNotThrow(() => p.complete(response), '错误响应不能重复解析对象或抛出异常');
    assert.equal(p.active.size, 0, '业务失败或响应损坏均关闭常驻提示');
    assert.ok(p.alerts.length || p.messages.length > 1, '向用户显示失败结果');
}
for (const response of [{code: 1, data: 'wxp://example'}, JSON.stringify({code: 1, data: 'wxp://example'})]) {
    const p = page(); p.complete(response);
    assert.equal(p.data.get('pay-url'), 'wxp://example');
    assert.equal(p.active.size, 0); assert.equal(p.messages.at(-1), '处理成功');
}
const p = page(); p.complete(null, true);
assert.equal(p.active.size, 0, '网络失败关闭常驻提示');
assert.equal(p.messages.at(-1), '识别请求失败，请稍后重试');
{
    const p = page();
    p.context.save();
    assert.ok(!p.requests.some(r => r.url.endsWith('/saveSetting')), '识别中不提交旧收款码');
    p.context.qrcode.decode = () => p.context.qrcode.callback('wxp://new');
    p.upload.choose({preview(run) {run(1, {}, 'data:image/png;base64,BB==');}});
    p.complete({code: 1, data: 'wxp://slow'});
    p.requests.find(r => r.url.endsWith('/getSettings')).done({code: 1, data: {wxpay: 'wxp://original'}});
    assert.equal(p.data.get('pay-url'), 'wxp://new', '旧识别回调及延迟到达的初始配置不能覆盖最新选择');
    assert.equal(p.active.size, 0);
}
{
    const p = page();
    vm.runInNewContext(source, p.context);
    p.complete({code: 1, data: 'wxp://previous-page'});
    assert.equal(p.data.get('pay-url'), undefined, '重新打开设置页后丢弃上一页未完成的识别');
}
// Two server failures must not overwrite the decoder's one global callback.
{
    const starts = [], released = [], requests = [], results = [];
    const context = {
        URL: {createObjectURL(file) {return 'blob:' + file;}, revokeObjectURL(url) {released.push(url);}},
        qrcode: {decode(url) {starts.push(url);}},
        Image: class {set src(value) {this.onerror();}},
        $: {post(path, body, done) {
            assert.equal(path, 'admin/qr/decode');
            const request = {done};
            requests.push(request);
            return {fail(callback) {request.failed = callback; return this;}, always() {return this;}};
        }}
    };
    context.window = context;
    vm.runInNewContext(fs.readFileSync('public/js/qr-upload.js', 'utf8'), context);
    for (const file of ['a', 'b']) {
        context.govmqDecodeQr(file, 'data:image/png;base64,QQ==', 'poster', value => results.push([file, value]));
    }
    requests[1].failed();
    requests[0].done('invalid JSON');
    assert.deepEqual(starts, ['blob:b']);
    const first = context.qrcode.callback;
    first('wxp://b');
    assert.deepEqual(starts, ['blob:b', 'blob:a']);
    first('late');
    context.qrcode.callback('wxp://a');
    assert.deepEqual(results, [['b', 'wxp://b'], ['a', 'wxp://a']]);
    assert.deepEqual(released, starts);
    assert.equal(context.qrcode.callback, null);
    context.qrcode.decode = () => {throw new Error('invalid image');};
    context.govmqDecodeQr('c', 'data:image/png;base64,QQ==', 'poster', value => results.push(['c', value]));
    requests[2].done({code: -1});
    assert.deepEqual(results.at(-1), ['c', '']);
    assert.equal(released.at(-1), 'blob:c');
}
console.log('系统设置上传、并发识别与失败恢复检查通过');
