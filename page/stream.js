function barcodeURL(link) {
    const target = new URL(link.href, location.href);
    shownGeometry = '';
    if (link.dataset.transportId === 'qr') {
        if (senderOptions()) {
            if (qrECC.value) target.searchParams.set('ecc', qrECC.value);
            if (senderRate(qrFPS)) target.searchParams.set('fps', String(senderRate(qrFPS)));
            if (!qrName.checked) target.searchParams.set('name', '0');
        }
        return target.href;
    }
    target.searchParams.set('module', jabModulePx()); // for the log
    if (senderOptions()) {
        if (jabColors?.value) target.searchParams.set('colors', jabColors.value);
        if (jabECC.value) target.searchParams.set('ecc', jabECC.value);
        if (!quietZone()) target.searchParams.set('quiet', '0');
        if (senderRate(jabFPS)) target.searchParams.set('fps', String(senderRate(jabFPS)));
        if (!jabName.checked) target.searchParams.set('name', '0');
    }
    const {area, single, version} = takeGeometry();
    if (area) target.searchParams.set('area', area.join('x'));
    if (single) target.searchParams.set('single', '1');
    if (version) target.searchParams.set('version', version);
    return target.href;
}
function openSender(link) {
    const name = link.dataset.name;
    clearCode();
    caption.textContent = name;
    activeBarcodeLink = link;
    senderTitle.textContent = link.dataset.transportId === 'jab' ? 'Send JAB Code' : 'Send QR';
    qrOptions.hidden = !senderOptions() || link.dataset.transportId !== 'qr';
    if (jabOptions) jabOptions.hidden = !senderOptions() || link.dataset.transportId !== 'jab';
    /* Preparation status is separate from the symbol stage. */
    stopQrPreparing();
    qrPrepareTimer = setTimeout(() => {
        if (!qrFrameShown()) {
            qrStatus.textContent = 'preparing ' + name;
            qrStatus.hidden = false;
        }
    }, 150);
    qrDialog.showModal();
    keepScreenOn();
    startStream(link);
}
for (const link of document.querySelectorAll('.barcode-transfer')) {
    link.addEventListener('click', e => {
        e.preventDefault();
        link.focus();
        openSender(link);
    });
}
function restartStream(backend) {
    if (!activeBarcodeLink || activeBarcodeLink.dataset.transportId !== backend || !qrDialog.open) return;
    stopQrPreparing();
    clearCode();
    startStream(activeBarcodeLink);
}
const restartJABStream = () => restartStream('jab');
if (jabColors) jabColors.addEventListener('change', restartJABStream);
for (const control of [jabECC, jabLayout, jabModule, jabQuiet, jabName]) if (control) control.addEventListener('change', restartJABStream);
relayoutJAB = restartJABStream;
for (const control of [qrECC, qrName]) control.addEventListener('change', () => restartStream('qr'));
for (const [field, backend] of [[qrFPS, 'qr'], [jabFPS, 'jab']]) {
    if (!field) continue;
    let rateTimer;
    field.addEventListener('change', () => {
        clearTimeout(rateTimer);
        rateTimer = setTimeout(() => {
            if (!field.validity.badInput && (!field.value || senderRate(field))) restartStream(backend);
        }, settleDelay);
    });
}
// The response stays open and brings one code after the other, each at
// the moment it is to be shown.
let streamRequest;
async function startStream(link) {
    streamRequest?.abort();
    const {signal} = streamRequest = new AbortController();
    watchDefaultRate(link);
    try {
        const response = await fetch(barcodeURL(link), {cache: 'no-store', signal});
        if (!response.ok) throw new Error(response.statusText);
        const [width, height] = response.headers.get('Code-Size').split('x').map(Number);
        const still = response.headers.has('Code-Still');
        const reader = response.body.getReader();
        let held = new Uint8Array(0);
        while (true) {
            const {done, value} = await reader.read();
            if (done) throw new Error('the stream ended');
            const joined = new Uint8Array(held.length + value.length);
            joined.set(held);
            joined.set(value, held.length);
            held = joined;
            while (held.length) {
                const size = 1 + 3 * (held[0] + 1) + width * height;
                if (held.length < size) break;
                drawCode(width, height, still, held.subarray(0, size));
                held = held.subarray(size);
            }
        }
    } catch {
        if (signal.aborted) return;
        senderFailed((qrFrameShown() ? 'Lost the stream of ' : 'Could not prepare ') + caption.textContent);
    }
}
function stopSending() { streamRequest?.abort(); }
// A browser may keep a page that was left, with its open requests, for
// the way back, and serve would go on sending to it.
window.addEventListener('pagehide', stopSending);
window.addEventListener('pageshow', e => { if (e.persisted && activeBarcodeLink) startStream(activeBarcodeLink); });
