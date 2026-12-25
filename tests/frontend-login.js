const fs = require('fs');
const vm = require('vm');
const assert = require('assert/strict');
const script = fs.readFileSync('public/admin/login.html','utf8').match(/<script>\s*([\s\S]*?)<\/script>/)[1];
const messages = [];
let failure;
const $ = selector => {
    const field = {on(){}, val(){return selector==='#user' ? 'testadmin' : 'test-password';},
        attr(){return field;}, text(value){if(selector==='#result')messages.push(value); return field;},
        toggleClass(){return field;}, find(){return field;}, prop(){return field;}, addClass(){return field;}, removeClass(){return field;}};
    return field;
};
$.trim = value=>value.trim();
$.post = () => {
    const request = {done(){return request;}, fail(callback){failure=callback; return request;}, always(){return request;}};
    return request;
};
const context = {$, window:{setTimeout(){},location:{}}};
vm.createContext(context);
vm.runInContext(script, context);
context.login();
failure({status:429,responseJSON:{code:-1,msg:'登录尝试过于频繁，请在 120 秒后重试'}});
assert.equal(messages.at(-1),'登录尝试过于频繁，请在 120 秒后重试','前端显示限流等待时间');
failure({status:500});
assert.equal(messages.at(-1),'暂时无法连接服务，请检查运行环境');
failure({status:404});
assert.equal(messages.at(-1),'服务路由未配置，请检查代理地址和启动配置');
console.log('登录限流提示检查通过');
