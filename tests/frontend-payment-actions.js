const fs = require('fs'), vm = require('vm'), assert = require('assert/strict');
const script = fs.readFileSync('public/js/payment-actions.js', 'utf8');
function page(options, voices = [], blocked = false) {
    const buttonEvents = new Map(), windowEvents = new Map(), voiceEvents = new Map();
    const copies = [], downloads = [], spoken = [], errors = [];
    let destroyed = 0;
    const button = {addEventListener(k, v) { buttonEvents.set(k, v); }, removeEventListener(k) { buttonEvents.delete(k); }};
    const document = {
        getElementById(id) { return id === 'wxpay' ? button : {src: '/enQrcode?url=wxp%3A%2F%2Ftest'}; },
        body: {appendChild() {}},
        createElement() { return {click() { downloads.push({href: this.href, filename: this.download}); }, remove() {}}; }
    };
    const window = {
        ClipboardJS: function (el, config) {
            assert.equal(el, button); copies.push(config.text());
            this.on = () => {}; this.destroy = () => { destroyed++; };
        },
        layer: {msg(message) { errors.push(message); }},
        speechSynthesis: {getVoices() { return voices; }, speak(utterance) { if (blocked) throw new Error('playback blocked'); spoken.push(utterance); }, cancel() {}, addEventListener(k, v) { voiceEvents.set(k, v); }, removeEventListener(k) { voiceEvents.delete(k); }},
        SpeechSynthesisUtterance: function (text) { this.text = text; },
        addEventListener(k, v) { windowEvents.set(k, v); }, removeEventListener(k) { windowEvents.delete(k); }
    };
    vm.runInNewContext(script, {window, document});
    const dispose = window.govmqStartPaymentActions({pending: true, mobile: true, amount: '19.98', orderId: '202611251234567890123456', ...options});
    return {copies, downloads, spoken, errors, click() { buttonEvents.get('click')?.(); }, dispose, get destroyed() { return destroyed; }, buttonEvents, voiceEvents};
}
let p = page();
p.click(); p.click(); p.click();
assert.deepEqual(p.copies, ['19.98'], '剪贴板仅初始化一次，保留完整实付金额');
assert.equal(p.downloads.length, 1, '重复点击只保存一次，不触发新的按钮点击');
assert.equal(p.downloads[0].filename, 'wechat-pay-202611251234567890123456.png');
assert.equal(p.downloads[0].href, '/enQrcode?url=wxp%3A%2F%2Ftest');
p.dispose(); p.dispose();
assert.equal(p.destroyed, 1, '离开页面后销毁唯一剪贴板实例');
assert.equal(p.buttonEvents.size, 0);
for (const options of [{pending: false}, {mobile: false}]) {
    p = page(options); p.click(); assert.equal(p.copies.length, 0); assert.equal(p.downloads.length, 0);
}
p = page({voice: true}, [{lang: 'zh-CN', localService: false}]);
assert.equal(p.spoken.length, 0, '禁止使用远程语音发送订单金额');
const voices = [];
p = page({voice: true}, voices);
voices.push({lang: 'zh-CN', localService: true});
p.voiceEvents.get('voiceschanged')(); p.voiceEvents.get('voiceschanged')();
assert.equal(p.spoken.length, 1, '语音异步可用后仅播报一次');
assert.ok(p.spoken[0].text.includes('19.98'));
p.dispose(); assert.equal(p.voiceEvents.size, 0);
assert.doesNotThrow(() => {p = page({voice: true}, [{lang: 'zh-CN', localService: true}], true);}, '浏览器阻止自动播报不能中断支付初始化');
p.click(); assert.equal(p.downloads.length, 1);
console.log('支付页复制、下载与本地语音检查通过');
