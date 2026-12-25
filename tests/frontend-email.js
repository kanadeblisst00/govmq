const fs = require('fs');
const vm = require('vm');
const assert = require('assert/strict');
const script = fs.readFileSync('public/admin/email.html', 'utf8').match(/<script>\s*([\s\S]*?)<\/script>/)[1];
const fields = new Map();
let load, save, renders = 0;
const requests = [];
const $ = selector => {
    if (!fields.has(selector)) fields.set(selector, {value: '', attributes: {}});
    const field = fields.get(selector);
    const api = {
        val(value) { if (arguments.length === 0) return field.value; field.value = value; return api; },
        attr(name, value) { field.attributes[name] = value; return api; },
        on(_event, callback) { save = callback; }
    };
    return api;
};
$.post = (url, data, callback) => {
    if (typeof data === 'function') load = data;
    else { requests.push({url, data}); callback({code: 1}); }
};
const layui = {form: {render() { renders++; }}, use(_modules, callback) { callback(); }};
vm.runInNewContext(script, {$, layui, layer: {msg() {}}});
load({code: 1, host: 'smtp.example.test', port: '587', encryption: 'tls',
    from_name: '测试', user_name: 'test-user', from: 'sender@example.test', passwordConfigured: true});
assert.equal($('#encryption').val(), 'tls', '读取已保存的 STARTTLS 模式');
assert.equal(renders, 2, '异步读取后刷新 Layui 下拉控件');
assert.equal($('#password').val(), '', '读取时不回填密码');
save();
assert.equal(requests.at(-1).data.encryption, 'tls', '保存时提交明确的传输方式');
assert.equal(requests.at(-1).data.port, '587', '保留用户配置端口');
assert.equal(requests.at(-1).data.password, '', '空密码保留已有凭据');
load({code: 1, passwordConfigured: false});
assert.equal($('#encryption').val(), 'ssl', '旧接口没有加密字段时使用原模式');
$('#password').val('new-synthetic-password');
save();
assert.equal(requests.at(-1).data.password, 'new-synthetic-password', '提交输入的新凭据');
assert.equal($('#password').val(), '', '保存成功后清空密码输入');
console.log('邮件配置前端检查通过');
