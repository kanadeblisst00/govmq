const fs = require('fs');
const vm = require('vm');
const assert = require('assert/strict');
const fields = new Map();
const $ = selector => {
    if (!fields.has(selector)) {
        const field = {value: '', val(value) {
            if (!arguments.length) return field.value;
            field.value = value; return field;
        }, prop(name, value) { field[name] = value; return field; }, data() { return field; }, attr() { return field; }, removeAttr() { return field; }};
        fields.set(selector, field);
    }
    return fields.get(selector);
};
$.trim = value => String(value == null ? '' : value).trim();
const requests = [], messages = [];
$.post = (url, data) => requests.push({url, data});
const context = {$, layui: {use() {}}, layer: {msg(message) { messages.push(message); }}};
vm.runInNewContext(fs.readFileSync('public/admin/setting.html', 'utf8').match(/<script>\s*([\s\S]*?)<\/script>/)[1], context);
for (const [id, value] of Object.entries({user: 'testadmin', pid: '1001', key: 'fixture', close: '7'})) {
    $('#' + id).val(value);
}
context.save();
assert.equal(requests.length, 1, '空邮箱和无限制留空必须允许提交');
assert.equal(requests[0].data.email, '', '空邮箱提交给服务端以清除原配置');
for (const name of ['user', 'pass', 'currentPassword', 'newPassword', 'confirmPassword']) {
    assert.equal(name in requests[0].data, false, '商户配置不提交管理员凭据');
}
for (const name of ['timeInterval', 'payNum', 'bdNum']) {
    assert.equal(requests[0].data[name], '0', '无限制必须使用服务端接受的整数零');
    $('#' + name).val('  ');
}
context.save();
assert.equal(requests[1].data.payNum, '0', '仅空白字符也视为无限制');
$('#timeInterval').val(' 60 '); $('#payNum').val('4'); $('#bdNum').val('-1');
context.save();
assert.equal(requests[2].data.timeInterval, '60');
assert.equal(requests[2].data.payNum, '4');
assert.equal(requests[2].data.bdNum, '-1', '非法值不能被悄悄改成无限制，交给服务端拒绝');
$('#pid').val(''); context.save();
assert.equal(requests.length, 3, '必填商户参数仍需校验');
assert.equal(messages.at(-1), '请输入商户ID');
console.log('系统设置可选字段保存检查通过');

const html = fs.readFileSync('public/admin/setting.html', 'utf8');
const action = html.match(/<form[^>]+action="([^"]+)"[^>]+onsubmit="[^"]*saveCredentials/)[1];
assert.equal(action, '/admin/index/changeCredentials');
assert.equal((html.match(/type="password"/g) || []).length, 3);
assert.doesNotMatch(html.match(/<input[^>]+id="user"[^>]*>/)[0], /readonly/);
let reset = 0, reloads = 0;
const form = {action, reset() { reset++; }};
context.window = {setTimeout(callback) { callback(); }, location: {reload() { reloads++; }}};
context.govmqEscapeHtml = String;
context.layui.form = {render() {}};
$.post = (url, data) => {
    const request = {url, data, done(fn) { this.success = fn; return this; },
        fail(fn) { this.failure = fn; return this; }, always(fn) { this.final = fn; return this; }};
    requests.push(request);
    return request;
};
context.getState();
requests.at(-1).data({code: 1, data: {user: 'testadmin'}});
$('#user').val('newadmin');
context.getState();
requests.at(-1).data({code: 1, data: {user: 'testadmin'}});
assert.equal($('#user').val(), 'newadmin', '刷新商户设置不覆盖编辑中的管理员账号');
const count = requests.length;
context.saveCredentials(form);
assert.equal(messages.at(-1), '请输入当前密码');
$('#currentPassword').val(' old password ');
$('#newPassword').val(' 新密码 ');
context.saveCredentials(form);
assert.equal(requests.length, count, '未验证当前密码或确认不一致时不提交');
$('#confirmPassword').val(' 新密码 ');
context.saveCredentials(form);
context.saveCredentials(form);
assert.equal(requests.length, count + 1, '禁止重复提交');
const change = requests.at(-1);
assert.equal(change.url, action);
assert.deepEqual({...change.data}, {user: 'newadmin', currentPassword: ' old password ', newPassword: ' 新密码 ', confirmPassword: ' 新密码 '});
change.failure({status: 429, responseJSON: {msg: '请等待 30 秒'}});
change.final();
assert.equal(messages.at(-1), '请等待 30 秒');
assert.equal($('#saveCredentialsButton').disabled, false);
context.saveCredentials(form);
requests.at(-1).success({code: -1, msg: '当前密码错误'});
requests.at(-1).final();
assert.equal(messages.at(-1), '当前密码错误');
assert.equal(reloads, 0);
$('#newPassword').val(''); $('#confirmPassword').val('');
context.saveCredentials(form);
assert.equal(requests.at(-1).data.newPassword, '');
requests.at(-1).success({code: 1});
requests.at(-1).final();
assert.equal(reset, 1);
assert.equal(reloads, 1);
assert.equal($('#saveCredentialsButton').disabled, true);
console.log('管理员凭据独立保存、校验、失败重试与退出检查通过');
