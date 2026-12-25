const fs = require('fs');
const vm = require('vm');
const assert = require('assert/strict');

const assets = process.argv[2] || 'public';
const html = fs.readFileSync(assets + '/admin/mcp.html', 'utf8');
const script = html.match(/<script>\s*([\s\S]*?)<\/script>/)[1];

// Verify admin navigation registers MCP page metadata and mcp.html starts with a direct .page-heading.
const navHtml = fs.readFileSync(assets + '/aaa.html', 'utf8');
assert.ok(navHtml.includes("'MCP 服务'"), 'aaa.html 应登记 MCP 服务菜单图标与说明');
const markup = html.split('<script>')[0];
assert.match(markup.trimStart(), /^<section class="page-heading" id="mcpPageRoot">/, 'mcp.html 顶层应为直接子级 page-heading 以避免重复标题');
assert.ok(!markup.includes('id="mcpCreateForm"'), '签发令牌表单应移入弹框，不平铺在主页面');
assert.ok(!markup.includes('id="mcpAuditBody"'), '调用审计列表应移入弹框，不平铺在主页面');
assert.ok(!markup.includes('id="mcpClientSnippet"'), '客户端配置示例应移入弹框，不平铺在主页面');

const nodes = new Map();
const rootElement = {id: 'mcpPageRoot'};
let checkboxes = [];

function makeNode(selector) {
    if (!nodes.has(selector)) {
        const node = {
            selector,
            0: selector === '#mcpPageRoot' ? rootElement : {},
            length: 1,
            value: selector === '#mcpExpiresIn' ? '2592000' : '',
            textContent: '',
            htmlContent: '',
            attrs: {},
            classes: new Set(),
            props: {},
            visible: true,
            handlers: [],
            val(v) {
                if (arguments.length) { this.value = v; return this; }
                return this.value;
            },
            text(v) {
                if (arguments.length) { this.textContent = String(v); return this; }
                return this.textContent;
            },
            html(v) {
                if (arguments.length) {
                    this.htmlContent = String(v);
                    if (selector === '#mcpScopeGrid') {
                        checkboxes = [...this.htmlContent.matchAll(/value="([^"]+)"/g)].map(m => ({
                            value: m[1],
                            checked: false,
                            val() { return this.value; },
                            prop(name, val) {
                                if (arguments.length > 1) { this.checked = !!val; return this; }
                                return this.checked;
                            }
                        }));
                    }
                    return this;
                }
                return this.htmlContent;
            },
            attr(name, v) {
                if (arguments.length > 1) { this.attrs[name] = String(v); return this; }
                return this.attrs[name];
            },
            prop(name, v) {
                if (arguments.length > 1) { this.props[name] = v; return this; }
                return this.props[name];
            },
            addClass(c) { this.classes.add(c); return this; },
            removeClass(c) { this.classes.delete(c); return this; },
            show() { this.visible = true; return this; },
            hide() { this.visible = false; return this; },
            toggle() { this.visible = !this.visible; return this; },
            on(event, delegateOrFn, maybeFn) {
                if (typeof delegateOrFn === 'function') this.handlers.push({event, fn: delegateOrFn});
                else this.handlers.push({event, delegate: delegateOrFn, fn: maybeFn});
                return this;
            }
        };
        nodes.set(selector, node);
    }
    return nodes.get(selector);
}

const $ = selector => {
    if (typeof selector === 'object' && selector !== null) return selector;
    if (selector === '#mcpScopeGrid input.mcp-scope-checkbox') {
        return {
            length: checkboxes.length,
            each(fn) {
                checkboxes.forEach((box, idx) => fn.call(box, idx, box));
            }
        };
    }
    return makeNode(selector);
};
$.trim = value => String(value == null ? '' : value).trim();

const requests = [];
$.post = (url, dataOrCb, maybeCb) => {
    let data = null, cb = dataOrCb;
    if (typeof dataOrCb !== 'function') {
        data = dataOrCb;
        cb = maybeCb;
    }
    const req = {
        url,
        data,
        cb,
        failFn: null,
        alwaysFn: null,
        fail(fn) { this.failFn = fn; return this; },
        always(fn) { this.alwaysFn = fn; return this; }
    };
    requests.push(req);
    return req;
};

const messages = [];
const confirms = [];
const modals = new Map();
const openedModals = [];
let nextModalId = 100;
const layer = {
    msg(text) { messages.push(text); },
    confirm(text, _opts, fn) { confirms.push({text, fn}); },
    open(opts) {
        const id = ++nextModalId;
        const entry = {id, opts, closed: false};
        modals.set(id, entry);
        openedModals.push(entry);
        // Reset modal-scoped handlers so repeated openings get clean bindings.
        for (const idMatch of (opts.content || '').matchAll(/id="([^"]+)"/g)) {
            const node = makeNode('#' + idMatch[1]);
            node.handlers = [];
            if (idMatch[1] === 'mcpExpiresIn') node.value = '2592000';
            else if (idMatch[1] === 'mcpTokenName') node.value = '';
        }
        if (typeof opts.success === 'function') opts.success({}, id);
        return id;
    },
    close(id) {
        const entry = modals.get(id);
        if (entry && !entry.closed) {
            entry.closed = true;
            if (typeof entry.opts.end === 'function') entry.opts.end();
        }
    }
};

const pendingModules = [];
const layui = {
    use(_names, fn) {
        pendingModules.push(fn);
    }
};

const copied = [];
const escapeHtml = value => String(value == null ? '' : value).replace(/[&<>"']/g, ch => ({
    '&': '&amp;', '<': '&lt;', '>': '&gt;', '"': '&quot;', "'": '&#39;'
}[ch]));

const context = {
    $,
    layui,
    layer,
    window: {location: {origin: 'https://pay.example.test'}, innerWidth: 1280, innerHeight: 800},
    document: {},
    navigator: {
        clipboard: {
            writeText(text) {
                copied.push(text);
                return Promise.resolve();
            }
        }
    },
    Array,
    Number,
    String,
    Math,
    JSON,
    govmqEscapeHtml: escapeHtml,
    govmqFormatTime: ts => Number(ts) ? 'T:' + ts : '无'
};

vm.runInNewContext(script, context);
assert.equal(requests.length, 0, '必须等待 Layui 模块加载完成后再请求 MCP 数据');

while (pendingModules.length) pendingModules.shift()();
assert.deepEqual(requests.map(r => r.url), ['admin/index/getMcpTokens'], '首页初始化仅加载令牌列表，审计按需在弹框中加载');

// Deliver token list with XSS payload and max int64 BIGINT ID.
const bigId = '9223372036854775807';
requests[0].cb({
    code: 1,
    data: {
        enabled: true,
        endpoint: '/mcp',
        allowed_origins: ['https://agent.example.test'],
        page: 1, limit: 20, count: 102, active_count: 1,
        scope_catalog: [
            {resource: 'stats', label: '数据总览', actions: ['read']},
            {resource: 'orders', label: '交易订单', actions: ['read', 'write', 'delete']}
        ],
        items: [
            {
                id: bigId,
                name: '<img src=x onerror=alert(1)>',
                scopes: ['orders:read', 'stats:read'],
                created_at: 1700000000,
                expires_at: 0,
                revoked_at: 0,
                last_used_at: 0,
                active: true,
                status: 'active'
            },
            {
                id: '9223372036854775806',
                name: 'revoked-token',
                scopes: ['stats:read'],
                created_at: 1700000000,
                expires_at: 0,
                revoked_at: 1700000100,
                last_used_at: 0,
                active: false,
                status: 'revoked'
            }
        ]
    }
});

assert.equal($('#mcpEndpointUrl').text(), 'https://pay.example.test/mcp');
assert.equal($('#mcpStatusBadge').text(), '已开启');

const tokensHtml = $('#mcpTokensBody').html();
assert.ok(!tokensHtml.includes('<img src=x'), '令牌名称必须 HTML 转义');
assert.ok(tokensHtml.includes('&lt;img src=x onerror=alert(1)&gt;'));
assert.ok(tokensHtml.includes('data-id="' + bigId + '"'), '必须保持 BIGINT 字符串 ID');
assert.ok(tokensHtml.includes('全部只读 (2)'), '权限列应展示精简摘要按钮');

assert.equal($('#mcpTokenSummary').text(), '共 102 个（有效 1）');
assert.equal($('#mcpTokenPageInfo').text(), '第 1 / 6 页');
$('#mcpTokenNext').handlers[0].fn();
assert.deepEqual({...requests.at(-1).data}, {page: '2', limit: '20'});
requests.at(-1).cb({code: 1, data: {enabled: true, count: 20, active_count: 1, page: 2, limit: 20, items: []}});
assert.equal(requests.at(-1).data.page, '1', '删除末页最后一项后应回到有效页');
// Restore page 1 tokenMap for modal tests.
requests.at(-1).cb(requests[0].lastResponse || {
    code: 1,
    data: {
        enabled: true,
        endpoint: '/mcp',
        allowed_origins: ['https://agent.example.test'],
        page: 1, limit: 20, count: 2, active_count: 1,
        items: [
            {
                id: bigId,
                name: '<img src=x onerror=alert(1)>',
                scopes: ['orders:read', 'stats:read'],
                created_at: 1700000000, expires_at: 0, revoked_at: 0, last_used_at: 0,
                active: true, status: 'active'
            },
            {
                id: '9223372036854775806',
                name: 'revoked-token',
                scopes: ['stats:read'],
                created_at: 1700000000, expires_at: 0, revoked_at: 1700000100, last_used_at: 0,
                active: false, status: 'revoked'
            }
        ]
    }
});

// 1. Test Connect Config modal.
$('#mcpOpenConnectModal').handlers.find(h => h.event === 'click').fn();
const connectModal = openedModals.at(-1);
assert.equal(connectModal.opts.title, 'MCP 接入配置');
assert.ok(connectModal.opts.content.includes('https://pay.example.test/mcp'));
assert.ok(connectModal.opts.content.includes('https://agent.example.test'));
$('#mcpCopyConnectSnippet').handlers.find(h => h.event === 'click').fn();
assert.ok(copied.at(-1).includes('https://pay.example.test/mcp'));
layer.close(connectModal.id);

// 2. Test Scopes Detail modal with XSS title escaping.
const scopesHandler = $('#mcpTokensBody').handlers.find(h => h.delegate === '.mcp-btn-scopes').fn;
scopesHandler.call({attr(k) { return k === 'data-id' ? bigId : ''; }});
const scopesModal = openedModals.at(-1);
assert.ok(!scopesModal.opts.title.includes('<img src=x'), '权限弹框标题必须转义令牌名');
assert.ok(scopesModal.opts.content.includes('交易订单'));
assert.ok(scopesModal.opts.content.includes('数据总览'));
layer.close(scopesModal.id);

// 3. Test Audit modal (global + per-token + close stale guard).
$('#mcpOpenAuditModal').handlers.find(h => h.event === 'click').fn();
const auditModal = openedModals.at(-1);
assert.equal(auditModal.opts.title, '工具调用审计');
assert.equal(requests.at(-1).url, 'admin/index/getMcpAudit');
assert.equal(requests.at(-1).data.tokenId, undefined);
requests.at(-1).cb({
    code: 1,
    data: {
        count: 1,
        page: 1,
        limit: 20,
        items: [{
            id: '1',
            token_id: bigId,
            token_name: '<script>x</script>',
            tool_name: 'orders_list',
            outcome: 'success',
            error_code: '',
            client_ip: '127.0.0.1',
            created_at: 1700000200
        }]
    }
});
assert.ok(!$('#mcpAuditBody').html().includes('<script>x'), '审计日志令牌名必须 HTML 转义');
layer.close(auditModal.id);

// Per-token audit button opens filtered modal.
const rowAuditHandler = $('#mcpTokensBody').handlers.find(h => h.delegate === '.mcp-btn-audit').fn;
rowAuditHandler.call({
    attr(k) { return k === 'data-id' ? bigId : 'Token A'; }
});
const filteredAuditModal = openedModals.at(-1);
assert.equal(requests.at(-1).url, 'admin/index/getMcpAudit');
assert.equal(requests.at(-1).data.tokenId, bigId);
assert.equal($('#mcpAuditFilterLabel').text(), '令牌：Token A');
// Reset filter inside audit modal.
$('#mcpAuditResetFilter').handlers.find(h => h.event === 'click').fn();
assert.equal(requests.at(-1).data.tokenId, undefined);
assert.equal($('#mcpAuditFilterLabel').text(), '全部令牌');
const staleAuditReq = requests.at(-1);
layer.close(filteredAuditModal.id);
// Stale audit response after closing modal must not update DOM.
$('#mcpAuditBody').html('sentinel');
staleAuditReq.cb({code: 1, data: {count: 1, page: 1, limit: 20, items: [{tool_name: 'stale_tool'}]}});
assert.equal($('#mcpAuditBody').html(), 'sentinel', '关闭审计弹框后旧响应不得写入 DOM');

// 4. Test Create Token modal, presets, validation, double-submit guard, and Created Secret modal.
$('#mcpOpenCreateModal').handlers.find(h => h.event === 'click').fn();
const createModal = openedModals.at(-1);
assert.equal(createModal.opts.title, '签发 MCP 令牌');
assert.equal(createModal.opts.shadeClose, false);
assert.equal(checkboxes.length, 4);
assert.equal($('#mcpScopeCount').text(), '已选 4 / 4 项');

$('#mcpPresetRead').handlers.find(h => h.event === 'click').fn();
assert.equal($('#mcpScopeCount').text(), '已选 2 / 4 项');
$('#mcpPresetClear').handlers.find(h => h.event === 'click').fn();
assert.equal($('#mcpScopeCount').text(), '已选 0 / 4 项');
$('#mcpTokenName').val('Agent 1');
context.createMcpTokenSubmit();
assert.equal(messages.at(-1), '请至少选择一项权限范围');

$('#mcpPresetAll').handlers.find(h => h.event === 'click').fn();
const beforeCreate = requests.length;
context.createMcpTokenSubmit();
context.createMcpTokenSubmit();
assert.equal(requests.length, beforeCreate + 1, '签发令牌应防止重复提交');
const createReq = requests.at(-1);
assert.equal(createReq.url, 'admin/index/createMcpToken');
assert.equal(createReq.data.name, 'Agent 1');
assert.equal(createReq.data.scopes, 'stats:read,orders:read,orders:write,orders:delete');
assert.equal(createReq.data.expiresIn, '2592000');

const plaintext = 'mcp_' + 'a'.repeat(64);
createReq.cb({
    code: 1,
    data: {
        id: '10',
        name: 'Agent 1',
        token: plaintext,
        endpoint: '/mcp'
    }
});
createReq.alwaysFn();
assert.equal(createModal.closed, true, '签发成功后应关闭创建弹框');
const createdModal = openedModals.at(-1);
assert.equal(createdModal.opts.title, '新令牌已签发');
assert.equal(createdModal.opts.shadeClose, false);
assert.ok(createdModal.opts.content.includes(plaintext));
$('#mcpCopyCreatedToken').handlers.find(h => h.event === 'click').fn();
assert.equal(copied.at(-1), plaintext);

// 5. Test revoke button passes exact BIGINT string ID and revoking newly created token closes secret modal.
const revokeHandler = $('#mcpTokensBody').handlers.find(h => h.delegate === '.mcp-btn-revoke').fn;
revokeHandler.call({
    attr(k) { return k === 'data-id' ? bigId : '<b>unsafe</b>'; }
});
assert.equal(confirms.length, 1);
assert.ok(!confirms[0].text.includes('<b>unsafe</b>'), '确认弹窗必须转义令牌名');
const beforeRevoke = requests.length;
confirms[0].fn(1);
assert.equal(requests.length, beforeRevoke + 1);
assert.equal(requests.at(-1).url, 'admin/index/revokeMcpToken');
assert.deepEqual({...requests.at(-1).data}, {id: bigId});

// Test delete button on inactive token passes exact BIGINT string ID.
const deleteHandler = $('#mcpTokensBody').handlers.find(h => h.delegate === '.mcp-btn-delete').fn;
deleteHandler.call({
    attr(k) { return k === 'data-id' ? '9223372036854775806' : 'revoked-token'; }
});
confirms[1].fn(2);
assert.equal(requests.at(-1).url, 'admin/index/deleteMcpToken');
assert.deepEqual({...requests.at(-1).data}, {id: '9223372036854775806'});

// Revoking the currently displayed newly-created token closes and clears its secret modal.
revokeHandler.call({attr(k) { return k === 'data-id' ? '10' : 'Agent 1'; }});
confirms.at(-1).fn(3);
requests.at(-1).cb({code: 1});
assert.equal(createdModal.closed, true, '撤销刚签发的令牌后应关闭明文展示弹框');
assert.equal(context.mcpView.createdToken, '', '关闭明文弹框后必须清除内存中的明文令牌');

// 6. Stale response guard after page navigation.
const staleReq = requests[0];
nodes.get('#mcpPageRoot')[0] = {id: 'otherPage'};
staleReq.cb({code: 1, data: {enabled: false, endpoint: '/stale', items: []}});
assert.equal($('#mcpEndpointUrl').text(), 'https://pay.example.test/mcp', '离开页面后旧响应不得覆盖 DOM');

console.log('后台 MCP 管理页前端检查通过');
