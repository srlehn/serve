// Blob-backed classic workers inherit the local page's origin. No fetch,
// importScripts URL, service worker, or local HTTP server is needed.
function offlineWorker(id) {
    const asset = offlineAssets.modules[id];
    const source = offlineAssets.loader + '\n' +
        'self.serveLoadWasm = async imports => {\n' +
        'const bytes = Uint8Array.from(atob(' + JSON.stringify(asset.wasm) + '), c => c.charCodeAt(0));\n' +
        'const decoded = new Blob([bytes]).stream().pipeThrough(new DecompressionStream("gzip"));\n' +
        'return WebAssembly.instantiate(await new Response(decoded).arrayBuffer(), imports);\n};\n' + asset.worker;
    const url = URL.createObjectURL(new Blob([source], {type: 'text/javascript'}));
    try {
        return new Worker(url);
    } finally {
        URL.revokeObjectURL(url);
    }
}

// The sender dialog, frame geometry, fullscreen and close handling are
// shared with the HTTP page. Only the frame source differs.
const localFile = document.querySelector('#localFile');
const sendButtons = [...document.querySelectorAll('.offline-send')];
let sender, senderTimer, frameURL, pendingFrameURL, sendGeneration = 0;
function updateSendButtons() {
    for (const button of sendButtons) button.disabled = !localFile.files.length;
}
localFile.addEventListener('change', updateSendButtons);
updateSendButtons();

function stopOfflineSender() {
    sendGeneration++;
    clearTimeout(senderTimer);
    if (sender) sender.terminate();
    sender = null;
    if (frameURL) URL.revokeObjectURL(frameURL);
    if (pendingFrameURL) URL.revokeObjectURL(pendingFrameURL);
    frameURL = pendingFrameURL = null;
    shownGeometry = '';
}

function resetOfflineFrame() {
    const next = new Image();
    next.alt = 'Optical transfer stream';
    next.src = blankFrame;
    stream.replaceWith(next);
    stream = next;
    lastFit = '';
}

function jabSettings() {
    return {colors: jabColorCount(), ecc: developerMode ? Number(jabECC.value) : 0, noQuietZone: !quietZone(), ...takeGeometry()};
}

async function startOfflineSender(file, button) {
    stopOfflineSender();
    stopQrPreparing();
    resetOfflineFrame();
    const generation = sendGeneration;
    const backend = button.dataset.transportId;
    activeBarcodeLink = button;
    caption.textContent = file.name;
    senderTitle.textContent = backend === 'jab' ? 'Send JAB Code' : 'Send QR';
    qrOptions.hidden = !developerMode || backend !== 'qr';
    jabOptions.hidden = !developerMode || backend !== 'jab';
    if (!qrDialog.open) {
        button.focus();
        qrDialog.showModal();
    }
    qrPrepareTimer = setTimeout(() => {
        if (!qrFrameShown()) {
            qrStatus.textContent = 'preparing ' + file.name;
            qrStatus.hidden = false;
        }
    }, 150);

    function fail(message) {
        if (generation !== sendGeneration) return;
        stopOfflineSender();
        stopQrPreparing();
        resetOfflineFrame();
        qrStatus.textContent = message;
        qrStatus.hidden = false;
    }

    try {
        if (file.size > 64 * 1024 * 1024) throw new Error('file exceeds 64 MiB limit');
        const buffer = await file.arrayBuffer();
        if (generation !== sendGeneration) return;
        const worker = sender = offlineWorker('send');
        worker.onerror = e => fail(e.message || 'sender worker failed');
        worker.onmessageerror = () => fail('sender returned an unreadable frame');
        // The server's nominal rates, 2 fps for QR and its default for JAB
        // unless developer mode sets one, as display time per generated
        // frame; the worker's encoding comes on top. No reception assumed.
        const frameAfterDisplay = () => {
            const rate = backend === 'qr' ? developerMode && senderRate(qrFPS) || defaultQRRate
                : developerMode && senderRate(jabFPS) || defaultJABRate;
            senderTimer = setTimeout(() => {
                if (generation === sendGeneration) worker.postMessage({type: 'frame'});
            }, 1000 / rate);
        };
        worker.onmessage = async e => {
            if (generation !== sendGeneration) return;
            if (e.data.error) { fail(e.data.error); return; }
            if (e.data.ready) { worker.postMessage({type: 'frame'}); return; }
            // A still code stays until a setting changes it.
            if (e.data.frame === null) { frameAfterDisplay(); return; }
            if (!e.data.frame) { fail('sender returned no frame'); return; }
            try {
                // Keep the previous frame visible while decoding the next
                // PNG. Install the decoded frame at the existing geometry.
                const next = new Image();
                next.alt = 'Optical transfer stream';
                const url = pendingFrameURL = URL.createObjectURL(new Blob([e.data.frame], {type: 'image/png'}));
                next.src = url;
                await next.decode();
                if (generation !== sendGeneration) return;
                next.style.cssText = stream.style.cssText;
                stream.replaceWith(next);
                stream = next;
                if (frameURL) URL.revokeObjectURL(frameURL);
                frameURL = url;
                pendingFrameURL = null;
                frameReady();
                frameAfterDisplay();
            } catch (err) { fail(err.message); }
        };
        const settings = backend === 'jab' ? jabSettings() : {ecc: developerMode && qrECC.value || 'Q'};
        worker.postMessage({type: 'prepare', backend, name: file.name, buffer, ...settings}, [buffer]);
    } catch (err) { fail(err.message); }
}
for (const button of sendButtons) button.addEventListener('click', () => {
    if (localFile.files.length) startOfflineSender(localFile.files[0], button);
});
// The next frame the worker draws has the new settings and goes on where
// the last one stopped. Settings that no code can have end the sender, and
// the next change starts it again.
relayoutJAB = () => {
    if (!qrDialog.open || activeBarcodeLink.dataset.transportId !== 'jab') return;
    if (sender) sender.postMessage({type: 'change', ...jabSettings()});
    else if (localFile.files.length) startOfflineSender(localFile.files[0], activeBarcodeLink);
};
for (const control of [jabColors, jabECC, jabLayout, jabModule, jabQuiet]) control.addEventListener('change', () => relayoutJAB());
qrECC.addEventListener('change', () => {
    if (qrDialog.open && activeBarcodeLink?.dataset.transportId === 'qr' && localFile.files.length) {
        startOfflineSender(localFile.files[0], activeBarcodeLink);
    }
});
