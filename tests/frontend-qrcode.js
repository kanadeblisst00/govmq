const fs = require('fs');
const vm = require('vm');
const assert = require('assert/strict');
const fields = new Map();
const $ = selector => {
    if (!fields.has(selector)) {
        const values = {}, attrs = {}, data = {};
        const field = {
            val(value) { if (arguments.length === 0) return values.value || ''; values.value = value; return field; },
            attr(name, value) { if (arguments.length === 1) return attrs[name]; attrs[name] = value; return field; },
            removeAttr(name) { delete attrs[name]; return field; },
            data(name, value) { if (arguments.length === 1) return data[name]; data[name] = value; return field; }
        };
        fields.set(selector, field);
    }
    return fields.get(selector);
};
$.trim = value => String(value == null ? '' : value).trim();
const payload = "wxp://收款?a=1&b=two+words#尾%25&nested=enQrcode?url=keep'";
let config = {user:'testadmin',key:'test-key',pid:'1000',email:'owner@example.test',close:'5',wxpay:payload};
let saved, upload;
$.post = (url, data, callback) => {
    if (url.endsWith('getSettings')) data({code:1, data:config});
    else if (url.endsWith('saveSetting')) saved = data;
};
const script = fs.readFileSync('public/admin/setting.html', 'utf8').match(/<script>\s*([\s\S]*?)<\/script>/)[1];
const context = {$, layui:{use:(_names, fn)=>fn(), form:{render(){}}, upload:{render(options){upload=options;return {};}}},
    layer:{msg(){}}, govmqCsrfHeaders:()=>({}), qrcode:{decode(){}}, URL:{createObjectURL:()=> 'blob:test', revokeObjectURL(){}}};
context.window=context;
vm.createContext(context);
vm.runInContext(fs.readFileSync('public/js/qr-upload.js','utf8'),context);
vm.runInContext(script, context);
function checkPreview(value) {
    const preview = new URL($('#wximg').attr('src'), 'https://pay.example/');
    assert.equal(preview.searchParams.get('url'), value, '预览请求必须保留全部二维码内容');
    context.save();
    assert.equal(saved.wxpay, value, '保存必须提交原始内容，不能从预览地址反向截取');
}
checkPreview(payload);
upload.done({code:1, data:payload+'uploaded'});
checkPreview(payload+'uploaded');
upload.choose({preview(fn){fn(0, {}, 'data:image/png;base64,AAAA');}});
context.qrcode.callback(payload+'decoded');
checkPreview(payload+'decoded');
config = {...config, wxpay:''};
context.getState(); context.save();
assert.equal(saved.wxpay, '', '服务器清空后不能重新保存旧码');
assert.equal($('#wximg').attr('src'), undefined, '清空后移除旧预览');
const security = {window:{}, document:{querySelector:()=>null}};
vm.runInNewContext(fs.readFileSync('public/js/admin-security.js', 'utf8'), security);
for (const name of ['wxqrcodelist', 'addwxqrcode']) {
    let columns;
    const script = fs.readFileSync('public/admin/'+name+'.html', 'utf8').match(/<script>\s*([\s\S]*?)<\/script>/)[1];
    const table = {render(options){columns=options.cols[0]; return {reload(){}};}, on(){}};
    vm.runInNewContext(script, {$, govmqEscapeHtml:security.window.govmqEscapeHtml, govmqInstallCsrf(){},
        layui:{jquery:$, table, form:{on(){},render(){}}, upload:{render(){}}, use:(_names,fn)=>fn()}});
    const hostile = "wxp://test?x=' onerror='alert(1)' &y=\" onload=\"alert(2)\"><script>bad</script>";
    const source = 'enQrcode?url='+encodeURIComponent(hostile);
    if (name === 'wxqrcodelist') {
        const html = columns.find(c=>c.field==='state').templet({pay_url:hostile});
        assert.equal(html, '<img src="'+security.window.govmqEscapeHtml(source)+'"/>', '列表图片属性只包含编码后的二维码');
    } else {
        const html = columns.find(c=>c.field==='b64').templet({b64:source});
        assert.equal(html, "<img src='"+security.window.govmqEscapeHtml(source)+"'/>", '单引号属性也必须转义');
        assert.equal(columns.find(c=>c.field==='url').templet({url:hostile}), security.window.govmqEscapeHtml(hostile), '二维码内容作为文本展示');
    }
}
const bindingContext = {govmqFormatTime: security.window.govmqFormatTime, $, window:{location:{host:'pay.example'}},
    layui:{use:(_names,fn)=>fn(),form:{render(){}}},
    document:{getElementById:()=>null}, govmqCsrfHeaders:()=>({}),
    fetch:()=>Promise.resolve({ok:true,headers:{get:()=> 'image/png'},blob:()=>Promise.resolve({})})};
config = {...config,key:'long+key&scheme=weixin%3A%2F%2F#尾'};
vm.runInNewContext(fs.readFileSync('public/admin/jk.html','utf8').match(/<script>\s*([\s\S]*?)<\/script>/)[1], bindingContext);
assert.equal($('#input').val(),'pay.example/'+config.key,'手动绑定数据保留完整密钥');
assert.equal($('#pzqrcode').attr('src'),undefined,'绑定密钥不能进入图片请求 URL');
console.log('二维码预览与保存检查通过');
