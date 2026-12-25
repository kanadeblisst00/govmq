const fs = require('fs');
const vm = require('vm');
const assert = require('assert/strict');
const filters = {'#state': '', '#orderId': ''}, handlers = {}, reloads = [];
let renderState;
const $ = selector => ({val() { return filters[selector]; }, on(event, callback) { handlers[event] = callback; }});
const context = {$, govmqEscapeHtml: value => String(value), layui: {
    use(_names, callback) { callback(); },
    form: {on(event, callback) { handlers[event] = callback; }, render() {}},
    table: {render(options) { renderState = options.cols[0].find(c => c.field === "state").templet; return {reload(options) { reloads.push(options); }}; }, on(event, callback) {handlers[event] = callback;}}
}};
vm.runInNewContext(fs.readFileSync('public/admin/orderlist.html', 'utf8').match(/<script>\s*([\s\S]*?)<\/script>/)[1], context);
for (const [status, label] of [['pending', '待通知'], ['sending', '通知中'], ['failed', '通知失败'], ['', '请核对通知']]) {
    assert.ok(renderState({state: 2, notify_status: status}).includes(label));
}
filters['#orderId'] = 'FUNCTIONAL-001';
handlers.click();
assert.equal(reloads.at(-1).page.curr, 1, '第二页开始的新搜索必须回到第一页');
assert.equal(reloads.at(-1).where.orderId, 'FUNCTIONAL-001');
filters['#state'] = '-1';
handlers['select(state)']();
assert.equal(reloads.at(-1).page.curr, 1, '切换状态必须回到第一页');
assert.equal(reloads.at(-1).where.state, '-1');
assert.equal(reloads.at(-1).where.orderId, 'FUNCTIONAL-001', '状态筛选保留搜索条件');
filters['#orderId'] = ''; handlers.click();
assert.equal(reloads.at(-1).where.orderId, '', '清除搜索后可以恢复列表');
console.log('订单筛选分页检查通过');
const messages = [], requests = [];
context.layer = {confirm(_text, _options, done) {done();}, msg(text) {messages.push(text);}};
$.post = (url, done) => {requests.push(url); done({code: 1, msg: '已删除17笔；每批最多200笔，可继续执行'});};
for (const data of [{state: 1}, {state: 2, notify_status: 'pending'}, {state: 2, notify_status: 'sending'}]) {
    handlers['tool(test)']({event: 'bd', data});
    assert.equal(requests.length, 0, '已完成或正在处理的订单不重复提交');
}
for (const event of ['delGq', 'delLast']) {
    handlers['toolbar(test)']({event});
    assert.equal(messages.at(-1), '已删除17笔；每批最多200笔，可继续执行', '保留实际删除条数和批次限制');
}
assert.deepEqual(requests, ['admin/index/delGqOrder', 'admin/index/delLastOrder']);
