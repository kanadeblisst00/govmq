(function (window, $) {
    'use strict';

    window.govmqStartPayment = function (options) {
        var active = true;
        var countdown;
        var retry;
        var pending = Number(options.state) === 0;
        // 从服务端剩余时长建立本地截止点，避免访客设备时钟偏差影响有效期。
        var deadline = Date.now() + Math.max(0, Number(options.remainingSeconds)) * 1000;

        function stop() {
            active = false;
            window.clearInterval(countdown);
            window.clearTimeout(retry);
        }

        function expire() {
            stop();
            $('#orderbody').hide();
            $('#timeOut').show();
        }

        function renderCountdown() {
            var seconds = Math.max(0, Math.ceil((deadline - Date.now()) / 1000));
            $('#hour_show').text(Math.floor(seconds / 3600) + '时');
            $('#minute_show').text(String(Math.floor(seconds / 60) % 60).padStart(2, '0') + '分');
            $('#second_show').text(String(seconds % 60).padStart(2, '0') + '秒');
            if (seconds === 0) expire();
        }

        function schedule() {
            if (pending && Date.now() >= deadline) expire();
            if (active) retry = window.setTimeout(check, 1000);
        }

        function check() {
            if (pending && Date.now() >= deadline) expire();
            if (!active) return;
            $.post('/checkOrder', {orderId: options.orderId}, function (data) {
                // 在途查询仍可确认已收款，避免截止时刻隐藏已成功支付的结果。
                if (data.code === 1) {
                    stop();
                    window.location.href = data.data;
                    return;
                }
                if (!active) return;
                if (data.reason === 'expired' || data.reason === 'missing') {
                    expire();
                    return;
                }
                schedule();
            }).fail(schedule);
        }

        if (Number(options.state) === -1) expire();
        else {
            if (pending) {
                renderCountdown();
                if (active) countdown = window.setInterval(renderCountdown, 1000);
            }
            check();
        }
        return stop;
    };
}(window, window.jQuery));
