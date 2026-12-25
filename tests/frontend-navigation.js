const fs = require('fs');
const vm = require('vm');
const assert = require('assert/strict');

const assets = process.argv[2] || 'public';
const script = fs.readFileSync(assets + '/aaa.html', 'utf8').match(/<script>\s*([\s\S]*?)<\/script>/)[1];

for (const page of ['aaa.html', 'admin/login.html', 'payPage/pay.tmpl']) {
    const html = fs.readFileSync(assets + '/' + page, 'utf8');
    const base = page.startsWith('payPage/') ? 'https://example.test/payPage/pay' : 'https://example.test/';
    for (const [, value] of html.matchAll(/(?:src|href)="([^"]+\.(?:css|js|ico|png|jpg)(?:\?[^"]*)?)"/g)) {
        const resource = new URL(value, base);
        assert.ok(fs.existsSync(assets + resource.pathname), page + ' 缺失资源 ' + value);
    }
    if (page === 'aaa.html') {
        assert.equal(html.split('src="js/qr-upload.js"').length, 2);
        assert.ok(html.indexOf('js/llqrcode.js') < html.indexOf('js/qr-upload.js'));
    }
}

for (const cached of [false, true]) {
    const pending = [];
    const requests = [];
    const loaded = [], pages = [], displayed = [];
    const titles = [];
    let click, rendered = 0, menuHtml = '';
    const $ = selector => {
        const field = {
            length: 0,
            on(event, delegate, callback) {
                if (selector === '#v_menu' && event === 'click') click = callback;
                return field;
            },
            text(value) { if (selector === '#currentPageTitle') titles.push(value); return field; },
            html(value) { if (selector === '#LAY_preview') displayed.push(value); else menuHtml = value; return field; },
            empty() { return field; },
            data(key) { return selector[key]; },
            addClass() { return field; }, removeClass() { return field; },
            attr() { return field; }, find() { return field; }, prepend() { return field; }
        };
        return field;
    };
    $.get = (url, done) => {
        loaded.push(url);
        const page = {done};
        pages.push(page);
        return {fail(callback) {page.failed = callback;}};
    };
    const menu = [
        {name: '系统设置', url: 'admin/setting.html'},
        {name: '微信二维码', type: 'menu', node: [{name: '管理', url: 'admin/wxqrcodelist.html'}]}
    ];
    $.post = (url, callback) => {
        requests.push(url);
        callback(menu); // The menu response arrives immediately, before uncached modules.
    };
    const element = {render() { rendered++; }};
    const layui = {use(modules, callback) {
        const complete = () => {
            layui.element = element;
            layui.layer = {closeAll() {}};
            callback(...modules.map(name => layui[name]));
        };
        if (cached) complete(); else pending.push(complete);
    }};
    vm.runInNewContext(script, {$, layui, window: {location: {}}, document: {}, Intl, Date});
    if (!cached) {
        assert.deepEqual(requests, [], 'Uncached modules must finish before requesting the menu');
        assert.equal(typeof click, 'function', 'Navigation binding must not depend on the menu response');
        while (pending.length) pending.shift()();
    }
    assert.deepEqual(requests, ['getMenu']);
    assert.equal(rendered, 1);
    assert(menuHtml.includes('data-url="admin/setting.html"'));
    assert(menuHtml.includes('data-url="admin/wxqrcodelist.html"'));
    click.call({url: 'admin/setting.html', title: '系统设置'});
    click.call({url: 'admin/wxqrcodelist.html', title: '微信二维码 · 管理'});
    pages[2].done('管理');
    pages[1].done('系统设置');
    pages[0].failed();
    assert.deepEqual(displayed, ['管理'], '过时响应不插入页面或执行页面脚本');
    assert.deepEqual(loaded, ['main.html', 'admin/setting.html', 'admin/wxqrcodelist.html']);
    assert.deepEqual(titles, ['数据总览', '系统设置', '微信二维码 · 管理']);
}

for (const page of ['setting', 'email']) {
    const source = fs.readFileSync(assets + '/admin/' + page + '.html', 'utf8').match(/<script>\s*([\s\S]*?)<\/script>/)[1];
    const pending = [], requests = [], fields = new Map();
    let renders = 0;
    const $ = selector => {
        if (!fields.has(selector)) {
            const field = {
                value: '',
                val(value) { if (arguments.length) { field.value = value; return field; } return field.value; },
                on() { return field; }, data() { return field; },
                attr() { return field; }, removeAttr() { return field; }
            };
            fields.set(selector, field);
        }
        return fields.get(selector);
    };
    $.post = (url, callback) => {
        requests.push(url);
        callback(page === 'setting'
            ? {code: 1, data: {user: 'admin', key: 'fixture-key', close: '5', wxpay: ''}}
            : {code: 1, host: 'smtp.example.test', port: '587', encryption: 'tls'});
    };
    const modules = {form: {render() { renders++; }}, layer: {}, upload: {render() { return {}; }}};
    const layui = {use(names, callback) {
        pending.push(() => {
            for (const name of names) layui[name] = modules[name];
            callback();
        });
    }};
    vm.runInNewContext(source, {$, layui, govmqCsrfHeaders: () => ({})});
    assert.deepEqual(requests, [], page + ' must wait for its form module');
    while (pending.length) pending.shift()();
    assert.equal(requests.length, 1);
    assert.equal(renders, 2, page + ' renders initial controls and fetched values');
    assert.equal($(page === 'setting' ? '#user' : '#host').val(), page === 'setting' ? 'admin' : 'smtp.example.test');
}
console.log('后台导航异步加载检查通过');
