// serve steers a stream that sets no rate while it runs, and each
// new stream starts again at the same rate, so "default" alone says
// nothing; the rate on screen is asked for while the stream shows.
let defaultRateTimer;
function watchDefaultRate(link) {
    clearInterval(defaultRateTimer);
    if (!jabFPS) return;
    defaultRate = defaultJABRate;
    jabFPS.placeholder = 'default (' + defaultRate + ')';
    if (!senderOptions() || link.dataset.transportId !== 'jab' || senderRate(jabFPS)) return;
    const target = new URL('/diag/rate', location.href);
    target.searchParams.set('path', new URL(link.href, location.href).pathname);
    const update = async () => {
        if (!qrDialog.open || activeBarcodeLink !== link) { clearInterval(timer); return; }
        try {
            const response = await fetch(target, {cache: 'no-store'});
            if (!response.ok) return;
            const {fps} = await response.json();
            if (timer !== defaultRateTimer || activeBarcodeLink !== link) return;
            defaultRate = Number(fps.toFixed(1));
            jabFPS.placeholder = 'default (' + defaultRate + ')';
        } catch {
            // The server is gone, and the stream with it. One started
            // again has a new certificate, which the browser refuses.
            clearInterval(timer);
            if (timer === defaultRateTimer) {
                defaultRate = defaultJABRate;
                jabFPS.placeholder = 'default (' + defaultRate + ')';
            }
        }
    };
    const timer = defaultRateTimer = setInterval(update, 1000);
    update();
}
