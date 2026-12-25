(function (window, document) {
    'use strict';
    window.govmqStartPaymentActions = function (options) {
        var button = document.getElementById('wxpay');
        var clipboard, downloaded = false, disposed = false, spoken = false;
        var synthesis = window.speechSynthesis;
        function save() {
            var image = document.getElementById('show-qrcode');
            if (downloaded || !image || !image.src) return;
            var link = document.createElement('a');
            link.href = image.src;
            link.download = 'wechat-pay-' + options.orderId + '.png';
            document.body.appendChild(link);
            link.click();
            link.remove();
            downloaded = true;
        }
        function speak() {
            if (disposed || spoken) return;
            var voices = synthesis.getVoices();
            for (var i = 0; i < voices.length; i++) {
                // Remote voices can disclose the payment amount to their provider.
                if (!voices[i].localService || !/^zh(?:-|_|$)/i.test(voices[i].lang)) continue;
                var utterance = new window.SpeechSynthesisUtterance('你好，你本次订单实际金额为' + options.amount + '元，请按照金额进行付款。');
                utterance.voice = voices[i];
                utterance.lang = voices[i].lang;
                // Optional audio must not interrupt polling or supplement binding
                // when a browser blocks automatic playback.
                try {
                    synthesis.speak(utterance);
                    spoken = true;
                } catch (error) { return; }
                break;
            }
        }
        if (options.pending && options.mobile && button) {
            clipboard = new window.ClipboardJS(button, {text: function () { return String(options.amount); }});
            clipboard.on('error', function () { window.layer.msg('复制金额失败，请手动复制', {time: 2000, icon: 2}); });
            button.addEventListener('click', save);
        }
        if (options.voice && synthesis && window.SpeechSynthesisUtterance) {
            speak();
            synthesis.addEventListener('voiceschanged', speak);
        }
        function dispose() {
            if (disposed) return;
            disposed = true;
            if (clipboard) clipboard.destroy();
            if (button) button.removeEventListener('click', save);
            if (options.voice && synthesis) {
                synthesis.removeEventListener('voiceschanged', speak);
                if (spoken) synthesis.cancel();
            }
            window.removeEventListener('pagehide', dispose);
        }
        window.addEventListener('pagehide', dispose);
        return dispose;
    };
}(window, document));
