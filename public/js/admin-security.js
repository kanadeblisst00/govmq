(function (root) {
    'use strict';
    root.govmqFormatTime = function (seconds) {
        if (!Number(seconds)) return '无';
        var date = new Date(Number(seconds) * 1000);
        function pad(n) { return String(n).padStart(2, '0'); }
        return [date.getFullYear(), pad(date.getMonth() + 1), pad(date.getDate())].join('-')
            + ' ' + [date.getHours(), date.getMinutes(), date.getSeconds()].map(pad).join(':');
    };
    root.govmqEscapeHtml = function (value) {
        return String(value == null ? '' : value).replace(/[&<>"']/g, function (char) {
            return {'&': '&amp;', '<': '&lt;', '>': '&gt;', '"': '&quot;', "'": '&#39;'}[char];
        });
    };
    root.govmqCsrfHeaders = function () {
        var meta = document.querySelector('meta[name="csrf-token"]');
        return {'X-CSRF-Token': meta ? meta.content : ''};
    };
    root.govmqInstallCsrf = function (jquery) {
        if (!jquery || jquery.govmqCsrfInstalled) return;
        jquery.govmqCsrfInstalled = true;
        jquery.ajaxPrefilter(function (settings, original, xhr) {
            if (!settings.crossDomain && !/^(GET|HEAD|OPTIONS)$/i.test(settings.type)) {
                xhr.setRequestHeader('X-CSRF-Token', root.govmqCsrfHeaders()['X-CSRF-Token']);
            }
        });
    };
    root.govmqInstallCsrf(root.jQuery);
    if (root.layui) root.layui.use(['jquery'], function () { root.govmqInstallCsrf(root.layui.jquery); });
})(window);
