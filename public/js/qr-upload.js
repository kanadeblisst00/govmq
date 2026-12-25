(function (root) {
    'use strict';

    // llqrcode has a single mutable callback. Keep its image loads in order.
    var queue = [];
    function runNext() {
        if (!queue.length) return;
        var task = queue[0], url, finished = false;
        function complete(text) {
            if (finished) return;
            finished = true;
            if (root.qrcode) root.qrcode.callback = null;
            if (url) root.URL.revokeObjectURL(url);
            try {
                task.done(typeof text === 'string' ? text : '');
            } finally {
                queue.shift();
                runNext();
            }
        }
        if (!root.qrcode || !root.URL) return complete('');
        try {
            url = root.URL.createObjectURL(task.file);
            root.qrcode.callback = complete;
            root.qrcode.decode(url);
        } catch (error) {
            if (finished) throw error;
            complete('');
        }
    }
    function local(file, done) {
        queue.push({file: file, done: done});
        if (queue.length === 1) runNext();
    }

    function remote(preview, showProgress, done) {
        var progress = showProgress && layer.msg('处理中', {icon: 16, shade: 0.01, time: 0});
        var payload = preview.split(',')[1] || '';
        $.post('admin/qr/decode', 'base64=' + encodeURIComponent(payload), function (data) {
            if (typeof data === 'string') {
                try { data = JSON.parse(data); }
                catch (error) { return done('', '识别服务返回无效响应，请稍后重试'); }
            }
            if (data && data.code === 1 && typeof data.data === 'string' && data.data) {
                done(data.data);
            } else {
                done('', !showProgress && data && typeof data.msg === 'string' ? data.msg : '');
            }
        }).fail(function () {
            done('', '识别请求失败，请稍后重试');
        }).always(function () {
            if (showProgress) layer.close(progress);
        });
    }

    /** 将大图缩到最长边 maxSide，减小 POST 体积并提高识别成功率 */
    function shrinkImageDataUrl(dataUrl, maxSide, done) {
        var img = new Image();
        img.onload = function () {
            var w = img.width, h = img.height;
            if (!w || !h || Math.max(w, h) <= maxSide) {
                done(dataUrl);
                return;
            }
            var scale = maxSide / Math.max(w, h);
            var cw = Math.max(1, Math.round(w * scale));
            var ch = Math.max(1, Math.round(h * scale));
            var preview = dataUrl;
            try {
                var canvas = document.createElement('canvas');
                canvas.width = cw;
                canvas.height = ch;
                var ctx = canvas.getContext('2d');
                ctx.fillStyle = '#fff';
                ctx.fillRect(0, 0, cw, ch);
                ctx.drawImage(img, 0, 0, cw, ch);
                preview = canvas.toDataURL('image/jpeg', 0.9);
            } catch (error) {
                // Browsers can reject a large canvas. Keep the original image.
            }
            done(preview);
        };
        img.onerror = function () {
            done(dataUrl);
        };
        img.src = dataUrl;
    }

    root.govmqDecodeQr = function (file, original, policy, done) {
        if (policy === 'poster') {
            shrinkImageDataUrl(original, 1000, function (preview) {
                remote(preview, false, function (text, error) {
                    if (text) return done(text, preview);
                    local(file, function (value) { done(value, preview, error); });
                });
            });
            return;
        }
        local(file, function (text) {
            if (text) return done(text, original);
            remote(original, true, function (value, error) { done(value, original, error); });
        });
    };
})(window);
