const fs = require('fs');
const path = require('path');
const vm = require('vm');
const assert = require('assert/strict');

const page = JSON.parse(fs.readFileSync(0, 'utf8'));
const handlers = new Map(), requests = [];
let timer = 0;
const $ = selector => ({
    text() {}, hide() {}, show() {}, append() {},
    on(event, callback) { handlers.set(`${selector}:${event}`, callback); }
});
$.post = (url, data, done) => {
    requests.push({url, data, done});
    return {fail() {}};
};
const context = {
    jQuery: $, $, Date, location: {href: ''},
    govmqStartPaymentActions(options) {
        assert.equal(options.orderId, page.orderId, '支付操作保留完整订单编号');
        assert.equal(options.pending, page.state === 0);
    },
    setInterval() {return ++timer;}, clearInterval() {},
    setTimeout() {return ++timer;}, clearTimeout() {},
    layer: {prompt(options, callback) {callback('buyer@example.test', 1);},
        close() {}, load() {}, closeAll() {}, msg() {}}
};
context.window = context;
vm.createContext(context);
vm.runInContext(fs.readFileSync(path.join(__dirname, '../public/js/payment-status.js'), 'utf8'), context);
const scripts = [...page.html.matchAll(/<script\b[^>]*>([\s\S]*?)<\/script>/gi)]
    .map(match => match[1]).filter(script => script.trim());
assert.ok(scripts.length, '支付页必须包含初始化脚本');
for (const script of scripts) {
    new vm.Script(script).runInContext(context);
}
const polls = requests.filter(request => request.url === '/checkOrder');
assert.equal(polls.length, page.state === -1 ? 0 : 1, '渲染后的页面按订单状态启动轮询');
if (polls.length) {
    assert.equal(polls[0].data.orderId, page.orderId, '轮询保留完整云端订单编号');
    polls[0].done({code: 1, data: 'https://merchant.example/return'});
    assert.equal(context.location.href, 'https://merchant.example/return', '成功回包触发商户跳转');
}
const supplement = handlers.get('#submitBd:click');
assert.equal(typeof supplement, 'function', '补单按钮完成事件绑定');
supplement();
const request = requests.find(request => request.url === '/submitBd');
assert.ok(request, '补单按钮实际发送申请');
assert.equal(request.data.orderId, page.orderId, '补单保留完整云端订单编号');
assert.equal(request.data.email, 'buyer@example.test');
