const fs = require('fs');
const vm = require('vm');
const assert = require('assert/strict');
const source = fs.readFileSync('public/js/payment-status.js', 'utf8');

function page(state = 0, remainingSeconds = 10) {
    let now = 2000000000000;
    let timerId = 0;
    const intervals = new Map(), timeouts = new Map(), elements = new Map(), requests = [];
    const $ = selector => {
        if (!elements.has(selector)) elements.set(selector, {});
        const element = elements.get(selector);
        return {text(value) {element.text = value;}, hide() {element.hidden = true;}, show() {element.hidden = false;}};
    };
    $.post = (url, data, done) => {
        const request = {url, data, done};
        requests.push(request);
        return {fail(callback) {request.fail = callback;}};
    };
    const window = {jQuery:$, location:{href:''},
        setInterval(fn) {intervals.set(++timerId, fn); return timerId;}, clearInterval(id) {intervals.delete(id);},
        setTimeout(fn) {timeouts.set(++timerId, fn); return timerId;}, clearTimeout(id) {timeouts.delete(id);}};
    vm.runInNewContext(source, {window, Date:{now:()=>now}});
    const stop = window.govmqStartPayment({orderId:'cloud-order', state, remainingSeconds});
    return {window, elements, requests, intervals, timeouts, stop,
        el:selector=>elements.get(selector),
        advance(ms) {now += ms; for (const tick of [...intervals.values()]) tick();},
        retry() {const [id, fn] = timeouts.entries().next().value; timeouts.delete(id); fn();}};
}

let p = page(-1);
assert.equal(p.requests.length, 0, '初始过期订单不查询');
assert.equal(p.intervals.size, 0, '初始过期订单不启动倒计时');
assert.equal(p.el('#orderbody').hidden, true);

p = page();
assert.equal(p.el('#second_show').text, '10秒', '以剩余时长消除访客时钟偏差');
assert.equal(p.requests[0].data.orderId, 'cloud-order');
p.requests[0].done({code:-1,reason:'expired',msg:'提示语可变',data:null});
assert.equal(p.timeouts.size, 0, '读取 reason 字段后停止过期轮询');
assert.equal(p.intervals.size, 0, '过期响应清除倒计时');

p = page();
p.requests[0].done({code:-1,reason:'missing',msg:'提示语可变',data:null});
assert.equal(p.timeouts.size, 0, '删除订单后停止轮询');

p = page();
p.requests[0].done({code:-1,msg:'订单未支付',data:null});
assert.equal(p.timeouts.size, 1);
p.advance(20000);
assert.equal(p.el('#orderbody').hidden, true, '后台标签页恢复后按截止点过期');
assert.equal(p.timeouts.size, 0, '本地过期清除重试');
assert.equal(p.intervals.size, 0);

p = page();
p.requests[0].fail();
p.retry();
assert.equal(p.requests.length, 2, '暂时网络失败后允许重试');
p.requests[1].done({code:1,data:'https://merchant.example/return'});
assert.equal(p.window.location.href, 'https://merchant.example/return');
assert.equal(p.intervals.size, 0, '支付成功清除计时器');
assert.equal(p.timeouts.size, 0);

p = page(2, 0);
assert.equal(p.requests.length, 1, '已收款订单超过截止时间仍可跳转');
p.requests[0].done({code:1,data:'https://merchant.example/paid'});
assert.equal(p.window.location.href, 'https://merchant.example/paid');

p = page(0, 86400);
assert.equal(p.el('#hour_show').text, '24时', '一天的有效期不能显示为零小时并提前关闭');
assert.equal(p.requests.length, 1);
p.stop();
assert.equal(p.intervals.size, 0);

p = page();
p.advance(20000);
p.requests[0].fail();
assert.equal(p.timeouts.size, 0, '过期后的在途失败不能重新启动轮询');
p.requests[0].done({code:1,data:'https://merchant.example/late-response'});
assert.equal(p.window.location.href, 'https://merchant.example/late-response', '在途成功响应仍以服务端结果为准');
console.log('支付页生命周期检查通过');
