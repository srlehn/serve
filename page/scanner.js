/* camera scanning: frames are decoded in the browser by the
   selected wasm scanner running in a worker; the file is saved on
   this device. A completed file stops scanning until the user starts another. */
const cameraButton = document.querySelector('.camera-open');
let scannerBackend = Object.freeze({
    id: cameraButton.dataset.scannerId,
    workerURL: cameraButton.dataset.workerUrl,
    idlePrompt: cameraButton.dataset.idlePrompt,
    transferLabel: cameraButton.dataset.transferLabel,
});
const camDialog = document.querySelector('.camera-dialog');
const scannerChoice = camDialog.querySelector('.scanner-choice');
const scannerButtons = scannerChoice
    ? [...scannerChoice.querySelectorAll('.scanner-choice-button')] : [];
const scannerChange = camDialog.querySelector('.scanner-change');
const cameraTitle = camDialog.querySelector('#camera-title');
const cameraClose = camDialog.querySelector('.close');
const video = camDialog.querySelector('video');
const camProgress = camDialog.querySelector('.progress');
const frameProgress = camDialog.querySelector('.frame-progress');
const cameraActions = camDialog.querySelector('.camera-actions');
const saveButton = camDialog.querySelector('.save');
const readingsButton = camDialog.querySelector('.save-readings');
const restartButton = camDialog.querySelector('.restart');
const anotherButton = camDialog.querySelector('.scan-another');
const receivedSummary = camDialog.querySelector('.received-summary');
const zoomControls = camDialog.querySelector('.zoom-controls');
const zoomLevel = camDialog.querySelector('#zoomLevel');
video.disablePictureInPicture = true; /* no popout into native PiP */
let scanTimer, camStream, scanWorker, scanBusy, scanning, openingCamera;
let cameraGeneration = 0;

function resetFrameProgress() {
    frameProgress.value = 0;
    frameProgress.max = 1;
    frameProgress.hidden = true;
}
/* center-focused zoom: native camera zoom when the track offers
   it, otherwise faked by scaling the preview and cropping the
   frames fed to the decoder. Driven by wheel and pinch. */
let camZoom = 1;
let cropZoom = 1; /* the part of camZoom the hardware cannot do */
function applyZoom() {
    camZoom = Math.min(8, Math.max(1, camZoom));
    cropZoom = camZoom;
    const track = camStream && camStream.getVideoTracks()[0];
    if (track && track.getCapabilities) {
        const range = track.getCapabilities().zoom;
        if (range && range.max > range.min) {
            const native = Math.min(range.max, Math.max(range.min, camZoom));
            track.applyConstraints({ advanced: [{ zoom: native }] }).catch(() => {});
            cropZoom = camZoom / native;
        }
    }
    video.style.transform = cropZoom > 1 ? 'scale(' + cropZoom + ')' : '';
    zoomLevel.textContent = camZoom.toFixed(1) + '×';
}
camDialog.querySelector('#zoomOut').addEventListener('click', () => { camZoom /= 1.25; applyZoom(); });
camDialog.querySelector('#zoomIn').addEventListener('click', () => { camZoom *= 1.25; applyZoom(); });
const stage = camDialog.querySelector('.camera-stage');
video.addEventListener('playing', () => stage.classList.add('live'));
video.addEventListener('emptied', () => stage.classList.remove('live'));
// The preview uses object-fit: contain. Keep the square guide inside
// the actual video, including when a phone rotates.
function fitGuide() {
    const w = video.videoWidth, h = video.videoHeight;
    if (!w || !h) return;
    const scale = Math.min(stage.clientWidth / w, stage.clientHeight / h);
    stage.style.setProperty('--guide-size', Math.floor(Math.min(w, h) * scale) + 'px');
}
video.addEventListener('resize', fitGuide);
if (window.ResizeObserver) new ResizeObserver(fitGuide).observe(stage);
window.addEventListener('resize', fitGuide);
stage.addEventListener('wheel', e => {
    e.preventDefault();
    camZoom *= e.deltaY < 0 ? 1.15 : 1 / 1.15;
    applyZoom();
}, { passive: false });
const endCameraPinch = onPinch(stage, factor => { camZoom *= factor; applyZoom(); });
function stopDecoder() {
    const worker = scanWorker;
    scanWorker = null;
    scanBusy = false;
    if (worker) worker.terminate();
}
function renderCameraActions() {
    cameraActions.hidden = saveButton.hidden && restartButton.hidden && anotherButton.hidden;
}
function decoderFailed(message) {
    qlog('scanner stopped ' + message);
    // A worker can fail before getUserMedia or video.play settles.
    // Invalidate that pending start so it cannot clear this error.
    if (openingCamera) stopScanning();
    scanning = false;
    stopDecoder();
    resetFrameProgress();
    camProgress.textContent = message;
    restartButton.hidden = false;
    renderCameraActions();
}
function loadDecoder() {
    if (scanWorker) return true;
    let worker;
    try {
        worker = decoderWorker(scannerBackend);
    } catch (err) {
        decoderFailed('decoder could not start: ' + err.message);
        return false;
    }
    scanWorker = worker;
    scanBusy = false;
    restartButton.hidden = true;
    renderCameraActions();
    qlog('scanner worker created');
    worker.addEventListener('message', e => {
        if (worker !== scanWorker) return;
        scanBusy = false;
        noteReading(e.data);
        scanResult(e.data);
        scanSoon();
    });
    worker.addEventListener('error', e => {
        /* log every worker death, even a stale one: the detail
           (if any survived) names the crash site */
        qlog('worker error event ' + (e.message || 'no detail')
            + ' at ' + (e.filename || '?') + ':' + (e.lineno || 0)
            + (worker !== scanWorker ? ' (stale worker)' : ''));
        if (worker !== scanWorker) return;
        decoderFailed('decoder stopped: ' + (e.message || 'worker error'));
    });
    worker.addEventListener('messageerror', () => {
        if (worker !== scanWorker) return;
        decoderFailed('decoder returned an unreadable result');
    });
    return true;
}
/* the decoder always gets the newest camera frame, as soon as it
   is free: a frame kept waiting shows a symbol the sender may
   already have replaced. scanSoon asks for the next frame after
   each result; the open scanner sets it. */
let scanSoon = () => {};
function restartDecoder() {
    if (!camStream) { startCamera(); return; }
    stopDecoder();
    camProgress.textContent = 'restarting decoder';
    if (!loadDecoder()) return;
    scanning = Boolean(camDialog.open && camStream);
    camProgress.textContent = '';
    video.setAttribute('aria-label', scannerBackend.idlePrompt);
}
/* explicit barcode selection: the camera stays dark until the
   user picks a symbology in the chooser, so a running preview is
   never mistaken for a decoder that has already locked onto the
   wrong code. Picking one starts that decoder fresh; the header
   change button returns here to switch. A pending received file
   stays saveable - the save flow is independent of the choice. */
function showChooser() {
    if (!scannerChoice) return;
    scannerChoice.hidden = false;
    stage.hidden = true;
    zoomControls.hidden = true;
    cameraActions.hidden = true;
    if (scannerChange) scannerChange.hidden = true;
    cameraTitle.textContent = 'Receive a file';
    camProgress.textContent = '';
    if (!camDialog.open) camDialog.showModal();
    scannerButtons[0].focus();
}
function selectScanner(button) {
    scannerBackend = Object.freeze({
        id: button.dataset.scannerId,
        workerURL: button.dataset.workerUrl,
        idlePrompt: button.dataset.idlePrompt,
        transferLabel: button.dataset.transferLabel,
    });
    cameraTitle.textContent = button.dataset.dialogTitle;
    frameProgress.setAttribute('aria-label',
        'received ' + scannerBackend.transferLabel + ' stream frames');
    qlog('scanner selected ' + scannerBackend.id);
    scannerChoice.hidden = true;
    stage.hidden = false;
    if (scannerChange) {
        scannerChange.textContent = scannerBackend.transferLabel;
        scannerChange.setAttribute('aria-label', scannerBackend.transferLabel + ', change barcode type');
        scannerChange.hidden = false;
    }
    cameraClose.focus();
    startCamera();
}
for (const button of scannerButtons) {
    button.addEventListener('click', () => selectScanner(button));
}
if (scannerChange) scannerChange.addEventListener('click', () => {
    restartButton.hidden = true;
    stopScanning();
    showChooser();
});
/* as serve writes the sizes in its list */
function fileSize(size) {
    if (size < 1024) return size + ' B';
    const unit = Math.min(3, Math.floor(Math.log2(size) / 10));
    return (size / 1024 ** unit).toFixed(1) + ' ' + ['KiB', 'MiB', 'GiB'][unit - 1];
}
/* What the decoder made of the camera frames, for whoever looks into a slow
   transfer. Only developer mode notes it, and serve is not needed for it. The
   names are those of the records at /diag. */
const maxReadings = 20000;
const fileIDText = result => result.fileID.toString(16).padStart(8, '0');
let readings = [], frameSent;
function noteReading(result) {
    if (!developerMode || !frameSent) return;
    const {started, ...reading} = frameSent;
    reading.decode_ms = Math.round(performance.now() - started);
    if (!result || result.miss) {
        reading.outcome = 'none';
        if (result) reading.error = result.miss;
    } else if (result.error) {
        reading.outcome = 'error';
        reading.error = result.detail || result.error;
    } else if (result.text !== undefined) {
        reading.outcome = 'text';
    } else if (result.sameAsLast) {
        reading.outcome = 'same_as_last';
    } else {
        reading.outcome = 'serve';
        reading.file_id = fileIDText(result);
        reading.have = result.have;
        reading.total = result.total;
    }
    if (readings.length === maxReadings) readings.shift();
    readings.push(reading);
}
/* The browser and its system with their main versions, as serve notes them of a
   phone too. The whole user agent can make a device one of few. */
function browserName() {
    const agent = navigator.userAgent;
    const find = names => {
        const name = names.find(name => agent.includes(name));
        return name ? (name + parseInt(agent.split(name)[1])).replace('NaN', '').trim() : 'other';
    };
    // many name others that they are like, so the order counts
    return find(['SamsungBrowser/', 'EdgA/', 'EdgiOS/', 'Edg/', 'OPR/', 'FxiOS/', 'CriOS/', 'Firefox/', 'Chrome/', 'Version/']).replace('Version', 'Safari') +
        ', ' + find(['iPhone OS ', 'CPU OS ', 'Android ', 'Windows NT ', 'Mac OS X ', 'CrOS ', 'Linux']).replace('CPU', 'iPad');
}
/* Other files that the camera saw are nobody's business who gets this one, and
   whoever has them could tell them by their IDs. */
function readingOfReceived({file_id, have, total, ...reading}) {
    if (file_id === undefined) return reading;
    if (file_id !== received.fileID) return {...reading, outcome: 'foreign'};
    return {...reading, file_id, have, total};
}
function readingsFile() {
    const date = received.at, two = n => String(n).padStart(2, '0');
    const time = [date.getFullYear(), two(date.getMonth() + 1), two(date.getDate())].join('.') + '_' +
        [two(date.getHours()), two(date.getMinutes()), two(date.getSeconds())].join(':');
    const about = {app: 'web page', device: browserName(), decoder: scannerBackend.id, camera: received.camera, bytes: received.data.byteLength};
    return new File([about, ...readings.map(readingOfReceived)].map(line => JSON.stringify(line) + '\n'),
        time + '_' + received.name + '_diag.jsonl', { type: 'application/octet-stream' });
}
function scanResult(result) {
    if (!result || result.miss) return;
    if (result.error) {
        qlog('scanner error ' + result.error);
        if (result.recoverable) {
            resetFrameProgress();
            camProgress.textContent = 'stream reset: ' + result.error;
            return;
        }
        decoderFailed(developerMode && result.detail ? result.detail : result.error);
        return;
    }
    /* the just-completed stream is still in view - ignore it (the
       receiver compares only against the last stream id) */
    if (result.sameAsLast) return;
    /* an ordinary code, not part of a stream */
    if (result.text !== undefined) {
        qlog('scanner read an ordinary code, characters=' + result.text.length);
        setReceived({ text: result.text });
        return;
    }
    if (result.done) {
        qlog('scanner complete file=' + result.fileID + ' bytes=' + result.data.byteLength);
        frameProgress.hidden = false;
        frameProgress.max = Math.max(1, Number(result.total) || 1);
        frameProgress.value = frameProgress.max;
        camProgress.textContent = 'received ' + result.name;
        setReceived({ name: result.name, data: result.data, fileID: fileIDText(result) });
    } else {
        const total = Math.max(1, Number(result.total) || 1);
        const have = Math.min(total, Math.max(0, Number(result.have) || 0));
        frameProgress.hidden = false;
        frameProgress.max = total;
        frameProgress.value = have;
        const file = result.name ? result.name + ' (' + fileSize(result.size) + '), ' : '';
        camProgress.textContent = 'receiving ' + file + have + ' of ' + total + ' frames';
    }
}

/* Keep a single completed file, or the text of an ordinary code,
   until the user deliberately starts another. */
let received, saving = false, saveRequested = false;
window.addEventListener('beforeunload', e => {
    if (received && !saveRequested) { e.preventDefault(); e.returnValue = true; }
});
function setReceived(content) {
    received = content;
    received.at = new Date();
    if (camStream) {
        /* without the names by which a browser tells cameras apart */
        const {deviceId, groupId, ...camera} = camStream.getVideoTracks()[0].getSettings();
        received.camera = camera;
    }
    saveRequested = false;
    stopScanning();
    renderReceived();
}
async function saveFile(file) {
    if (navigator.canShare && navigator.canShare({ files: [file] })) {
        await navigator.share({ files: [file] });
        return;
    }
    const dl = document.createElement('a');
    const objectURL = URL.createObjectURL(file);
    dl.href = objectURL;
    dl.download = file.name;
    dl.click();
    setTimeout(() => URL.revokeObjectURL(objectURL), 1000);
}
readingsButton.addEventListener('click', () => {
    saveFile(readingsFile()).catch(err => {
        if (err.name !== 'AbortError') document.querySelector('#receivedName').textContent = 'diagnostics not saved: ' + err.message;
    });
});
async function saveReceived() {
    if (!received || saving) return;
    if (received.text !== undefined) { copyReceived(); return; }
    saving = true;
    saveButton.disabled = true;
    anotherButton.disabled = true;
    try {
        await saveFile(new File([received.data], received.name, { type: 'application/octet-stream' }));
        saveRequested = true;
    } catch (err) {
        if (err.name !== 'AbortError') {
            qlog('save failed ' + err.message);
            document.querySelector('#receivedName').textContent = received.name + ' (save failed; try again)';
        }
    } finally {
        saving = false;
        saveButton.disabled = false;
        anotherButton.disabled = false;
    }
}
async function copyReceived() {
    const field = document.querySelector('#receivedText');
    const status = document.querySelector('#receivedName');
    try {
        await navigator.clipboard.writeText(received.text);
        saveRequested = true;
        status.textContent = 'copied';
    } catch {
        /* no clipboard without a secure page or the permission */
        field.focus();
        field.select();
        status.textContent = 'could not copy; the text is selected';
    }
}
function renderReceived() {
    receivedSummary.hidden = !received;
    saveButton.hidden = !received;
    readingsButton.hidden = !received || received.text !== undefined || !readings.length;
    anotherButton.hidden = !received;
    if (received) {
        /* the text can come from any code in view: show it as it is
           and offer no link to follow */
        const isText = received.text !== undefined, field = document.querySelector('#receivedText');
        field.hidden = !isText;
        field.value = isText ? received.text : '';
        document.querySelector('#receivedName').textContent = isText ? '' : received.name + ' (' + received.data.byteLength + ' bytes)';
        receivedSummary.querySelector('strong').textContent = isText ? 'Text received' : 'File received';
        receivedSummary.querySelector('small').hidden = isText;
        saveButton.textContent = isText ? 'Copy' : 'Save / share';
        stage.hidden = true;
        zoomControls.hidden = true;
        if (scannerChoice) scannerChoice.hidden = true;
        if (scannerChange) scannerChange.hidden = true;
        restartButton.hidden = true;
        cameraTitle.textContent = isText ? 'Received text' : 'Received file';
    }
    renderCameraActions();
}
anotherButton.addEventListener('click', () => {
    if (saving || !confirm('Discard what was received and scan another?')) return;
    received = null;
    saveRequested = false;
    renderReceived();
    if (scannerButtons.length > 1) showChooser();
    else startCamera();
});
/* stop everything the current scan owns: the timer, the decoder
   worker, and the camera track. Shared by the change
   button and the close handler, and it bumps the generation so an
   in-flight getUserMedia from the old session bails when it
   resolves. */
function stopScanning() {
    cameraGeneration++;
    openingCamera = false;
    cameraButton.disabled = false;
    zoomControls.hidden = true;
    endCameraPinch();
    scanning = false;
    clearInterval(scanTimer);
    stopDecoder();
    resetFrameProgress();
    video.pause();
    if (camStream) for (const t of camStream.getTracks()) t.stop();
    camStream = null;
    video.srcObject = null;
}
/* the camera button opens the dialog on the barcode chooser (see
   showChooser): no camera is requested and no frame is shown
   until a symbology is picked. With a single compiled-in scanner
   there is nothing to choose, so the camera starts at once. */
function openScanner() {
    if (openingCamera || camDialog.open) return;
    if (received) { renderReceived(); camDialog.showModal(); return; }
    qlog('camera open requested');
    if (!navigator.mediaDevices || !navigator.mediaDevices.getUserMedia) {
        /* camera access needs a secure context */
        if (offerSecurePage()) return;
        qlog('camera API unavailable');
        if (scannerChoice) scannerChoice.hidden = true;
        if (scannerChange) scannerChange.hidden = true;
        stage.hidden = false;
        cameraTitle.textContent = 'Receive ' + scannerBackend.transferLabel;
        camDialog.showModal();
        camProgress.textContent = isSecureContext ? 'camera API unavailable in this browser'
            : 'This page has no camera, as it was not opened with https.';
        return;
    }
    if (scannerButtons.length > 1) {
        showChooser();
        return;
    }
    startCamera();
}
async function startCamera() {
    if (openingCamera || received) return;
    const generation = ++cameraGeneration;
    stage.hidden = false;
    if (!scannerChoice) cameraTitle.textContent = 'Receive ' + scannerBackend.transferLabel;
    camZoom = 1;
    cropZoom = 1;
    video.style.transform = '';
    zoomLevel.textContent = '1×';
    openingCamera = true;
    cameraButton.disabled = true;
    resetFrameProgress();
    restartButton.hidden = true;
    renderCameraActions();
    camProgress.textContent = 'requesting camera permission';
    renderReceived();
    if (!camDialog.open) camDialog.showModal();
    if (!loadDecoder()) { openingCamera = false; cameraButton.disabled = false; return; }
    let pendingStream;
    try {
        /* ask for a high-resolution feed: with no resolution
           constraint iPhones hand out 480x640, which caps a
           filled frame at ~4 px/module - below the JAB
           detector's working range. ideal keeps the request
           soft (no OverconstrainedError); the 1024 px cap in
           captureFrame still bounds the decoder input. */
        pendingStream = await navigator.mediaDevices.getUserMedia({
            video: { facingMode: 'environment', width: { ideal: 1920 }, height: { ideal: 1080 } },
        });
    } catch (err) {
        if (generation !== cameraGeneration || !camDialog.open) return;
        qlog('camera request failed ' + err.name + ': ' + err.message);
        camProgress.textContent = err.name === 'NotAllowedError'
            ? 'This page may not use the camera. Load it again and allow the camera. If the browser does not ask, allow the camera for it in the settings of the phone.'
            : 'camera unavailable: ' + err.message;
        stopDecoder();
        openingCamera = false;
        cameraButton.disabled = false;
        restartButton.hidden = false;
        renderCameraActions();
        return;
    }
    if (generation !== cameraGeneration || !camDialog.open) {
        for (const track of pendingStream.getTracks()) track.stop();
        return;
    }
    camStream = pendingStream;
    readings = [];
    frameSent = null;
    scanBusy = false;
    camProgress.textContent = '';
    video.setAttribute('aria-label', scannerBackend.idlePrompt);
    video.srcObject = camStream;
    try {
        await video.play();
        if (generation !== cameraGeneration || !camDialog.open) return;
        qlog('camera preview started width=' + video.videoWidth + ' height=' + video.videoHeight);
    } catch (err) {
        if (generation !== cameraGeneration || !camDialog.open) return;
        qlog('camera preview failed ' + err.name + ': ' + err.message);
        camProgress.textContent = 'camera preview failed: ' + err.message;
        stopDecoder();
        for (const track of camStream.getTracks()) track.stop();
        camStream = null;
        video.srcObject = null;
        openingCamera = false;
        cameraButton.disabled = false;
        restartButton.hidden = false;
        renderCameraActions();
        return;
    }
    const canvas = document.createElement('canvas');
    const ctx = canvas.getContext('2d', { willReadFrequently: true });
    if (!ctx) {
        camProgress.textContent = 'camera frame processing is unavailable';
        stopDecoder();
        for (const track of camStream.getTracks()) track.stop();
        camStream = null;
        video.srcObject = null;
        openingCamera = false;
        cameraButton.disabled = false;
        restartButton.hidden = false;
        renderCameraActions();
        return;
    }
    scanning = Boolean(scanWorker);
    fitGuide();
    zoomControls.hidden = false;
    openingCamera = false;
    cameraButton.disabled = false;
    clearInterval(scanTimer);
    function captureFrame() {
        /* downscale: full camera resolution costs decode time
           without helping screen-displayed codes. The center
           crop covers the zoom the hardware did not do. */
        const sw = video.videoWidth / cropZoom;
        const sh = video.videoHeight / cropZoom;
        const sx = (video.videoWidth - sw) / 2;
        const sy = (video.videoHeight - sh) / 2;
        // A width-only limit makes portrait frames much larger than
        // landscape frames. Keep the whole frame and bound both axes.
        const scale = Math.min(1, 1024 / (scannerBackend.id === 'jab' ? Math.max(sw, sh) : sw));
        const width = Math.max(1, Math.round(sw * scale));
        const height = Math.max(1, Math.round(sh * scale));
        if (canvas.width !== width) canvas.width = width;
        if (canvas.height !== height) canvas.height = height;
        ctx.drawImage(video, sx, sy, sw, sh, 0, 0, canvas.width, canvas.height);
        const img = ctx.getImageData(0, 0, canvas.width, canvas.height);
        storeFrame(img);
        return img;
    }
    let framePending = false, lastFrame;
    function scanNewest(frame) {
        framePending = false;
        if (!scanning || scanBusy || !scanWorker || !video.videoWidth || frame === lastFrame) return;
        lastFrame = frame;
        try {
            const img = captureFrame();
            scanBusy = true;
            frameSent = {capture_ms: Date.now(), started: performance.now(), width: img.width, height: img.height};
            scanWorker.postMessage(
                { width: img.width, height: img.height, buffer: img.data.buffer },
                [img.data.buffer]);
        } catch (err) {
            decoderFailed('camera frame failed: ' + err.message);
        }
    }
    /* a camera picture is decoded once: a frame is named by its
       presented-frame count, or without the callback by the video
       time. The tick only restarts a chain that stopped, as when
       the worker was busy or the video not ready. */
    scanSoon = 'requestVideoFrameCallback' in video
        ? () => {
            if (framePending) return;
            framePending = true;
            video.requestVideoFrameCallback((now, meta) => scanNewest(meta.presentedFrames));
        }
        : () => scanNewest(video.currentTime);
    scanTimer = setInterval(scanSoon, 100);
}
cameraButton.addEventListener('click', openScanner);
if (scannerChoice) scannerChoice.querySelector('.receive-files').addEventListener('click', closeCamera);
cameraClose.addEventListener('click', closeCamera);
camDialog.addEventListener('cancel', e => { e.preventDefault(); closeCamera(); });
// Only the compact chooser has a backdrop; the scanner fills the viewport.
dismissOnBackdrop(camDialog, () => scannerChoice && !scannerChoice.hidden &&
    !document.documentElement.classList.contains('receive-start'));
saveButton.addEventListener('click', saveReceived);
restartButton.addEventListener('click', restartDecoder);
/* a tap on the preview re-fires the save sheet for the pending
   file: on iOS the auto-attempt at completion may have lacked a
   fresh gesture, and this tap supplies one */

function closeCamera() {
    qlog('camera closed');
    openingCamera = false;
    cameraButton.disabled = false;
    stopScanning();
    restartButton.hidden = true;
    renderCameraActions();
    camDialog.close();
    if (scannerChoice) scannerChoice.hidden = true;
    if (document.documentElement.classList.contains('receive-start')) {
        document.documentElement.classList.remove('receive-start');
        cameraButton.focus({preventScroll: true});
    }
}
