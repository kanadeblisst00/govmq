const fs = require('fs');
const vm = require('vm');
const assert = require('assert/strict');
const script = fs.readFileSync('public/admin/jk.html', 'utf8').match(/<script>\s*([\s\S]*?)<\/script>/)[1];

(async function () {
    for (const kind of ['success', 'unauthorized', 'json', 'detached']) {
        const requests = [], messages = [], revoked = [];
        const image = {isConnected: kind !== 'detached'};
        const field = {val() { return field; }, attr() { return field; }};
        const $ = () => field;
        $.post = (_url, callback) => callback({code: 1, data: {key: 'synthetic-private-key', jkstate: 1}});
        vm.runInNewContext(script, {
            $, layui: {form: {render() {}}, use(_modules, callback) { callback(); }},
            window: {location: {host: 'review.example:18443'}},
            document: {getElementById: () => image},
            govmqFormatTime: String,
            govmqCsrfHeaders: () => ({'X-CSRF-Token': 'synthetic-csrf'}),
            fetch: (url, options) => {
                requests.push({url, options});
                return Promise.resolve({ok: kind !== 'unauthorized', headers: {get: () => kind === 'json' ? 'application/json' : 'image/png'}, blob: () => Promise.resolve({})});
            },
            URL: {createObjectURL: () => 'blob:synthetic', revokeObjectURL: url => revoked.push(url)},
            layer: {msg: message => messages.push(message)}, Date
        });
        await new Promise(resolve => setImmediate(resolve));
        assert.equal(requests.length, 1);
        assert.equal(requests[0].url, '/admin/index/getmonitorqrcode');
        assert.equal(requests[0].options.method, 'POST');
        assert.equal(requests[0].options.headers['X-CSRF-Token'], 'synthetic-csrf');
        assert.equal(JSON.parse(requests[0].options.body).host, 'review.example:18443');
        assert(!JSON.stringify(requests).includes('synthetic-private-key'));
        if (kind === 'success') {
            assert.equal(image.src, 'blob:synthetic');
            image.onload();
            assert.deepEqual(revoked, ['blob:synthetic']);
        } else if (kind === 'detached') {
            assert.equal(image.src, undefined);
        } else {
            assert.equal(image.src, undefined);
            assert.equal(messages.length, 1);
        }
    }
    console.log('监控绑定密钥不进入请求 URL，鉴权失败处理及 Blob 释放检查通过');
})().catch(error => { console.error(error); process.exitCode = 1; });
