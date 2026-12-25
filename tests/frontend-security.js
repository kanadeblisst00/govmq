const fs = require('fs');
const vm = require('vm');
const assert = require('assert/strict');
let prefilter;
const context = {window: {jQuery: {ajaxPrefilter: fn => { prefilter = fn; }}}, document: {querySelector: () => ({content: 'test-token'})}};
vm.runInNewContext(fs.readFileSync('public/js/admin-security.js', 'utf8'), context);
const escape = context.window.govmqEscapeHtml;
assert.equal(escape('<img src=x onerror="alert(1)">&\''), '&lt;img src=x onerror=&quot;alert(1)&quot;&gt;&amp;&#39;');
assert.equal(context.window.govmqFormatTime('0'), '无');
assert.equal(context.window.govmqFormatTime(new Date(2026, 2, 4, 5, 6, 7).getTime()/1000), '2026-03-04 05:06:07');
let calls = [];
const xhr = {setRequestHeader: (...args) => calls.push(args)};
prefilter({type: 'POST', crossDomain: false}, {}, xhr);
assert.deepEqual(calls, [['X-CSRF-Token', 'test-token']]);
calls = [];
prefilter({type: 'POST', crossDomain: true}, {}, xhr);
prefilter({type: 'GET', crossDomain: false}, {}, xhr);
assert.equal(calls.length, 0);
let callback, captured;
const table = {render: () => ({reload() {}}), on: (event, fn) => { if (event === 'tool(test)') callback = fn; }};
const form = {on() {}, render() {}};
const layui = {table, form, use: (_mods, fn) => fn()};
const script = fs.readFileSync('public/admin/orderlist.html', 'utf8').match(/<script>\s*([\s\S]*?)<\/script>/)[1];
const requests = [];
const jq = () => ({val: () => '', on() {}});
jq.post = (url, body) => requests.push([url, body]);
const layer = {alert: value => {captured = value;}, confirm: (_text, options, callback) => (callback || options)(1), msg() {}, close() {}};
vm.runInNewContext(script, {$: jq, layui, layer, Date, govmqEscapeHtml: escape, govmqFormatTime: context.window.govmqFormatTime});
callback({event: 'info', data: {create_date: 0, pay_date: 0, close_date: 0, param: '<img src=x onerror="alert(1)">'}});
assert(!captured.includes('<img'));
assert(captured.includes('&lt;img'));
const largeRow = JSON.parse('{"data":[{"id":"9223372036854775807"}]}').data[0];
callback({event: 'bd', data: largeRow});
callback({event: 'del', data: largeRow});
const qrScript = fs.readFileSync('public/admin/wxqrcodelist.html', 'utf8').match(/<script>\s*([\s\S]*?)<\/script>/)[1];
vm.runInNewContext(qrScript, {$: jq, layui, layer, Date, govmqEscapeHtml: escape, govmqFormatTime: context.window.govmqFormatTime, console: {log() {}}});
callback({event: 'del', data: largeRow});
assert.deepEqual(requests, [
    ['admin/index/setBd', 'id=9223372036854775807'],
    ['admin/index/delOrder', 'id=9223372036854775807'],
    ['admin/index/delPayQrcode', 'id=9223372036854775807'],
]);
console.log('前端安全检查通过');
