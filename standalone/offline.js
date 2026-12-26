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

// The page's scanner asks for these. A file needs no secure page for the
// camera, and has no server that could store the frames.
function decoderWorker(backend) { return offlineWorker(backend.id); }
function offerSecurePage() { return false; }
function storeFrame() {}

// The sender dialog, frame geometry, fullscreen and close handling are
// shared with the HTTP page. Only the frame source differs.
const localFile = document.querySelector('#localFile');
const localFolder = document.querySelector('#localFolder');
const folderButton = document.querySelector('#folderButton');
const sendButtons = [...document.querySelectorAll('.offline-send')];
let sender, senderTimer, sendGeneration = 0;
// The sender's program and the GPU take long to start. A choice of files takes
// longer, so they start with it, and not already for one who only looks at the
// page.
let spare;
for (const input of [localFile, localFolder]) {
    input.addEventListener('click', () => {
        if (spare) return;
        spare = offlineWorker('send');
        spare.postMessage({type: 'warm'});
    });
    input.addEventListener('cancel', () => {
        spare?.terminate();
        spare = null;
    });
}
// With one way to send a file its button asks for the file, and there is
// nothing left to choose after that.
const oneWay = sendButtons.length === 1;
// What to send: a File, or a folder as {name, size, files} with a path and a
// File for each file in it, and a path alone for each folder.
let chosen, lastButton = sendButtons[0];
// The browser names the chosen files beside its own button, but not a folder.
function choose(item, folderName = 'Folder') {
    chosen = item;
    for (const button of sendButtons) button.disabled = !oneWay && !chosen;
    if (!oneWay) folderButton.querySelector('span').textContent = folderName;
}
// ownNames numbers the names that come again, as from two folders of a phone's
// photos, in the way of the apps. In an archive one file would take the place of
// the other, and on some computers also if only the case differs.
function ownNames(names) {
    const key = name => name.toLowerCase();
    const taken = new Set(names.map(key)), seen = new Set();
    return names.map(name => {
        if (!seen.has(key(name))) { seen.add(key(name)); return name; }
        const dot = name.lastIndexOf('.') > 0 ? name.lastIndexOf('.') : name.length;
        let own, n = 2;
        do own = name.slice(0, dot) + ' ' + n++ + name.slice(dot); while (taken.has(key(own)));
        taken.add(key(own));
        return own;
    });
}
// Several files go as a folder.
function chooseFiles(files) {
    const names = ownNames(files.map(({name}) => name));
    choose(files.length < 2 ? files[0] : {
        name: 'files', size: files.reduce((sum, {size}) => sum + size, 0), files: files.map((file, i) => ({path: names[i], file}))});
}
// A browser gives the files of a folder with their paths, and tells nothing of
// the folders in it. One that only knows files here gives them without a path.
function chooseFolder(files) {
    const name = files[0]?.webkitRelativePath.split('/')[0];
    if (!name) { chooseFiles(files); return; }
    const folder = {name, size: 0, files: []}, seen = new Set();
    for (const file of files) {
        const path = file.webkitRelativePath.slice(name.length + 1);
        for (let end = path.indexOf('/'); end > 0; end = path.indexOf('/', end + 1)) {
            const parent = path.slice(0, end);
            if (!seen.has(parent)) folder.files.push({path: parent});
            seen.add(parent);
        }
        folder.files.push({path, file});
        folder.size += file.size;
    }
    localFile.value = '';
    choose(folder, name);
}
for (const [input, take] of [[localFile, chooseFiles], [localFolder, chooseFolder]]) input.addEventListener('change', () => {
    take([...input.files]);
    if (oneWay && chosen) startOfflineSender(chosen, lastButton);
});
chooseFiles([...localFile.files]);
folderButton.hidden = !('webkitdirectory' in localFolder);
folderButton.addEventListener('click', () => {
    localFolder.value = ''; // the same folder again is a change too
    localFolder.click();
});

// addEntry adds a dropped file or folder with all that is in it.
async function addEntry(entry, path, folder) {
    if (entry.isFile) {
        const file = await new Promise((done, fail) => entry.file(done, fail));
        folder.files.push({path, file});
        folder.size += file.size;
        return;
    }
    if (path) folder.files.push({path});
    const reader = entry.createReader();
    while (true) {
        // a browser returns the entries of a large folder in parts
        const entries = await new Promise((done, fail) => reader.readEntries(done, fail));
        if (!entries.length) return;
        for (const child of entries) await addEntry(child, (path && path + '/') + child.name, folder);
    }
}
async function sendDropped(entries) {
    const single = entries.length === 1 && entries[0], names = ownNames(entries.map(({name}) => name));
    const folder = {name: single ? single.name : 'files', size: 0, files: []};
    try {
        for (const [i, entry] of entries.entries()) await addEntry(entry, single && !single.isFile ? '' : names[i], folder);
    } catch (err) {
        alert('Could not read ' + folder.name + ': ' + (location.protocol === 'file:'
            ? 'this browser gives no folders to a page that was opened from disk.' : err.message));
        return;
    }
    choose(single?.isFile ? folder.files[0].file : folder);
    if (camDialog.open) closeCamera();
    startOfflineSender(chosen, lastButton);
}
// The browser would open a dropped file in place of the page.
window.addEventListener('dragover', e => {
    if (!e.dataTransfer.types.includes('Files')) return;
    e.preventDefault();
    e.dataTransfer.dropEffect = 'copy';
});
window.addEventListener('drop', e => {
    if (!e.dataTransfer.types.includes('Files')) return;
    e.preventDefault();
    const entries = [...e.dataTransfer.items].filter(item => item.kind === 'file').map(item => {
        // Chromium reads no entry for a page that was opened from disk, but
        // gives it the file itself.
        const entry = item.webkitGetAsEntry(), file = item.getAsFile();
        return entry?.isDirectory ? entry : {name: file.name, isFile: true, file: done => done(file)};
    });
    if (entries.length) sendDropped(entries);
});

// The worker sends each code as a picture of one pixel per module, which can lie
// on the GPU. This way of showing it never copies it.
const streamContext = stream.getContext('bitmaprenderer', {alpha: false});
function drawCode({image, still}) {
    sizeCode(image.width, image.height);
    streamContext.transferFromImageBitmap(image);
    codeDrawn(still);
}

function stopSending() {
    sendGeneration++;
    clearTimeout(senderTimer);
    if (sender) sender.terminate();
    sender = null;
    shownGeometry = '';
    stopCalibration();
}

function jabSettings() {
    return {colors: jabColorCount(), ecc: developerMode && Number(jabECC.value) || defaultJABECC(), quietZone: quietZone() > 0, ...takeGeometry()};
}

async function startOfflineSender(file, button) {
    lastButton = button;
    stopSending();
    clearCode();
    const generation = sendGeneration;
    const backend = button.dataset.transportId;
    activeBarcodeLink = button;
    caption.textContent = file.name;
    showItems([...new Set((file.files || []).map(({path}) => path.split('/')[0]))]);
    senderTitle.textContent = backend === 'jab' ? 'Send JAB Code' : 'Send QR';
    qrOptions.hidden = !developerMode || backend !== 'qr';
    jabOptions.hidden = !developerMode || backend !== 'jab';
    if (!qrDialog.open) {
        button.focus();
        qrDialog.showModal();
        keepScreenOn();
    }
    showPreparing();

    function fail(message) {
        if (generation !== sendGeneration) return;
        stopSending();
        senderFailed(message);
    }

    try {
        if (file.size > 64 * 1024 * 1024) throw new Error('file exceeds 64 MiB limit');
        const files = await Promise.all((file.files || [{file}]).map(async ({path, file}) => (
            {path, buffer: await file?.arrayBuffer(), modified: file?.lastModified})));
        if (generation !== sendGeneration) return;
        const worker = sender = spare || offlineWorker('send');
        spare = null;
        worker.onerror = e => fail(e.message || 'sender worker failed');
        worker.onmessageerror = () => fail('sender returned an unreadable frame');
        // The rates of the served page, as time on screen. No reception assumed.
        const displayTime = () => 1000 / (backend === 'qr' ? developerMode && senderRate(qrFPS) || defaultQRRate
            : developerMode && senderRate(jabFPS) || defaultJABRate());
        const after = (ms, then) => {
            senderTimer = setTimeout(() => { if (generation === sendGeneration) then(); }, ms);
        };
        // The worker makes the codes while those before them are on screen, so
        // that its work does not slow the stream down. due is when the time of
        // the code on screen is over. A page that is hidden gets no frames of the
        // screen, so it asks for no more codes and the worker rests.
        // A code goes on the frame that is nearest to its time. By the first
        // frame after it, codes would take turns at being a frame early and late
        // whenever their times lie close to the frames.
        const halfFrame = 8;
        let due = 0;
        worker.onmessage = e => {
            if (generation !== sendGeneration) return;
            if (e.data.error) { fail(e.data.error); return; }
            if (e.data.ready) { worker.postMessage({type: 'frame'}); return; }
            // A still code stays until a setting changes it.
            if (e.data.frame === null) { after(displayTime(), () => worker.postMessage({type: 'frame'})); return; }
            if (!e.data.frame) { fail('sender returned no frame'); return; }
            const {still, fileID} = e.data.frame;
            after(due - performance.now() - 4 * halfFrame, () => requestAnimationFrame(function show(at) {
                if (generation !== sendGeneration) return;
                if (at + halfFrame < due) { requestAnimationFrame(show); return; }
                drawCode(e.data.frame);
                if (fileID && !still && !calibration) startCalibration(fileID);
                due = Math.max(due + displayTime(), at);
                worker.postMessage({type: 'frame'});
            }));
        };
        const settings = backend === 'jab' ? jabSettings() : {ecc: developerMode && qrECC.value || 'Q'};
        settings.noEarlyName = developerMode && !(backend === 'jab' ? jabName : qrName).checked;
        worker.postMessage({type: 'prepare', backend, name: file.name, folder: !!file.files, files, ...settings}, files.flatMap(({buffer}) => buffer || []));
    } catch (err) { fail(err.message); }
}
for (const button of sendButtons) button.addEventListener('click', () => {
    if (oneWay) {
        localFile.value = ''; // the same file again is a change too
        localFile.click();
    } else if (chosen) startOfflineSender(chosen, button);
});
// The next frame the worker draws has the new settings and goes on where
// the last one stopped. Settings that no code can have end the sender, and
// the next change starts it again.
relayoutJAB = () => {
    if (!qrDialog.open || activeBarcodeLink.dataset.transportId !== 'jab') return;
    if (sender) sender.postMessage({type: 'change', ...jabSettings()});
    else if (chosen) startOfflineSender(chosen, activeBarcodeLink);
};
for (const control of [jabColors, jabECC, jabLayout, jabModule, jabQuiet, jabFPS]) control.addEventListener('change', () => {
    // what was found for other settings may not suit these
    stopCalibration();
    tuned = {};
    relayoutJAB();
});
// These settings are not the symbol's, and the sender starts again with them.
for (const [control, backend] of [[qrECC, 'qr'], [qrName, 'qr'], [jabName, 'jab']]) control.addEventListener('change', () => {
    if (qrDialog.open && activeBarcodeLink?.dataset.transportId === backend && chosen) {
        startOfflineSender(chosen, activeBarcodeLink);
    }
});
