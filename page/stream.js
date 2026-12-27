// serve compresses a file once for all requests with the same number, so that
// other settings do not start with that again. It is another one each time that
// a file is sent, as the file may have changed.
let sendNumber;
function barcodeURL(link) {
    const target = new URL(link.href, location.href);
    target.searchParams.set('send', sendNumber);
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
        if (quietZone()) target.searchParams.set('quiet', '1');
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
    clearCode();
    caption.textContent = link.dataset.name;
    showItems(new URL(link.href, location.href).searchParams.getAll('file'));
    activeBarcodeLink = link;
    sendNumber = Math.random();
    compressed = false;
    senderTitle.textContent = link.dataset.transportId === 'jab' ? 'Send JAB Code' : 'Send QR';
    qrOptions.hidden = !senderOptions() || link.dataset.transportId !== 'qr';
    if (jabOptions) jabOptions.hidden = !senderOptions() || link.dataset.transportId !== 'jab';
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
const streamContext = stream.getContext('2d', {alpha: false});
// drawCode draws a code of internal/modulestream.
function drawCode(width, height, still, code) {
    const colors = code[0] + 1;
    const rgba = new Uint8Array(4 * colors).fill(255);
    for (let i = 0; i < colors; i++) rgba.set(code.subarray(1 + 3 * i, 4 + 3 * i), 4 * i);
    const palette = new Uint32Array(rgba.buffer);
    const image = streamContext.createImageData(width, height);
    const pixels = new Uint32Array(image.data.buffer);
    for (let i = 0, at = 1 + 3 * colors; i < pixels.length; i++) pixels[i] = palette[code[at + i]];
    sizeCode(width, height);
    streamContext.putImageData(image, 0, 0);
    codeDrawn(still);
}
// The response stays open and brings one code after the other, each at
// the moment it is to be shown.
let streamRequest;
async function startStream(link) {
    streamRequest?.abort();
    const {signal} = streamRequest = new AbortController();
    if (document.hidden) { stopSending(); return; } // followVisibility starts it
    watchDefaultRate(link);
    showPreparing();
    let reason = '';
    try {
        const response = await fetch(barcodeURL(link), {cache: 'no-store', signal});
        if (!response.ok) {
            reason = ': ' + (await response.text()).trim();
            throw new Error(response.statusText);
        }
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
        senderFailed((qrFrameShown() ? 'Lost the stream of ' : 'Could not prepare ') + caption.textContent + reason);
    }
}
function stopSending() { streamRequest?.abort(); }
// Nobody can scan a page that is not seen, and serve would go on encoding for
// it, even for one that was left and that the browser keeps for the way back.
// The next stream goes on with the parts after those of the last one.
function followVisibility() {
    if (document.hidden) stopSending();
    else if (activeBarcodeLink && streamRequest.signal.aborted) startStream(activeBarcodeLink);
}
document.addEventListener('visibilitychange', followVisibility);
window.addEventListener('pagehide', stopSending);
window.addEventListener('pageshow', followVisibility);
