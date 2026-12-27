// Runs in the page behind its own scripts, whose names it uses, and sends
// a line for each check to the test that started the browser.
(async () => {
    const lines = [];
    const check = (what, ok) => lines.push((ok ? 'ok ' : 'FAIL ') + what);
    async function until(what, ready) {
        for (const end = performance.now() + 10000; performance.now() < end; await new Promise(r => setTimeout(r, 20))) {
            if (ready()) { check(what, true); return; }
        }
        check(what + '; the page says "' + camProgress.textContent + '", "' + qrStatus.textContent + '"', false);
    }
    const scannerButton = id => scannerButtons.find(b => b.dataset.scannerId === id);
    const cameraIsOff = track => track.readyState === 'ended' && !camStream && !video.srcObject && !scanWorker && !scanning;
    window.confirm = () => true;

    async function transfers() {
        for (const link of document.querySelectorAll('.barcode-transfer[href*="file.txt"]')) {
            const id = link.dataset.transportId;
            link.click();
            await until(id + ' sender shows a code', () => qrDialog.open && qrFrameShown());
            const streamOnly = id === 'jab' ? [jabFPS, jabName] : [qrFPS, qrName];
            check(id + ' sender of one code offers no rate and no early name', stillCode && streamOnly.every(field => field.disabled));
            const {signal} = streamRequest;
            closeSender();
            check(id + ' sender offers both to the next file', streamOnly.every(field => !field.disabled));
            check(id + ' sender stops its stream', signal.aborted && !qrDialog.open && !qrFrameShown());
        }
        const fetchNow = window.fetch;
        window.fetch = async (...request) => {
            await new Promise(r => setTimeout(r, 800));
            return fetchNow(...request);
        };
        const said = what => {
            const text = qrStatus.getBoundingClientRect(), stage = senderStage.getBoundingClientRect();
            return !qrStatus.hidden && qrStatus.textContent === what + ' file.txt ...' && text.width === stage.width && text.height === stage.height;
        };
        document.querySelector('.barcode-transfer[data-transport-id="jab"][href*="file.txt"]').click();
        await until('a slow start says what it waits for', () => said('Compressing'));
        await until('its first code takes the place of that', () => qrFrameShown() && qrStatus.hidden);
        restartJABStream();
        await until('so does a slow start with other settings', () => said('Preparing'));
        window.fetch = fetchNow;
        closeSender();
        const missing = document.querySelector('.barcode-transfer[href*="file.txt"]').cloneNode();
        missing.href = missing.href.replace('file.txt', 'missing.txt');
        openSender(missing);
        await until('a missing file is reported', () => qrStatus.textContent.startsWith('Could not prepare') && qrStatus.textContent.includes(': it is not there') && !qrStatus.hidden);
        closeSender();
    }

    // Nobody scans a page that is not seen.
    async function hiding() {
        const turn = hidden => {
            Object.defineProperty(document, 'hidden', {value: hidden, configurable: true});
            document.dispatchEvent(new Event('visibilitychange'));
        };
        const link = document.querySelector('.barcode-transfer[data-transport-id="jab"][href*="file.txt"]').cloneNode();
        link.href = link.href.replace('file.txt', 'large.bin') + '?fps=10';
        openSender(link);
        await until('a stream runs', () => qrFrameShown() && !stillCode);
        const send = sendNumber;
        restartJABStream();
        await until('other settings start another stream', () => qrFrameShown());
        check('serve is asked to go on with the file', new URL(barcodeURL(link)).searchParams.get('send') === String(send));
        const {signal} = streamRequest;
        turn(true);
        check('a hidden page stops its stream and keeps its code', signal.aborted && qrFrameShown());
        const last = stream.toDataURL();
        turn(false);
        await until('it goes on once it is seen again', () => !streamRequest.signal.aborted && stream.toDataURL() !== last);
        closeSender();
        turn(true);
        turn(false);
        // opened in the background, as by a link that was middle-clicked
        turn(true);
        openSender(link);
        check('a hidden page asks for no codes', streamRequest.signal.aborted);
        restartJABStream();
        check('nor with other settings', streamRequest.signal.aborted && !qrFrameShown());
        turn(false);
        await until('it asks once it is seen', () => !streamRequest.signal.aborted && qrFrameShown());
        closeSender();
        openSender(link);
        check('the same file is read anew when it is sent again', sendNumber !== send);
        closeSender();
        check('a closed sender stays closed', streamRequest.signal.aborted && !qrDialog.open);
        delete document.hidden;
    }

    // The actions of the folder's row are for what is selected.
    async function selection() {
        const box = name => listing.querySelector('.file-entry[data-name="' + name + '"] .select');
        const links = [...folderRow.querySelectorAll('a')], before = links.map(link => link.href);
        const color = row => getComputedStyle(row).backgroundColor, plain = color(folderRow);
        const chosen = () => links.map(link => new URL(link.href).searchParams.getAll('file').sort().join());
        box('file.txt').click();
        check('one selected file goes by itself', chosen().every(names => names === 'file.txt') && selectAll.indeterminate);
        box('large.bin').click();
        check('two are selected', chosen().every(names => names === 'file.txt,large.bin') && folderName.textContent === '2 selected');
        document.activeElement.blur(); // a row with the focus stands out too
        check('the row that sends them stands out', color(folderRow) !== plain && color(folderRow) !== color(box('file.txt').closest('.file-entry')));
        const jab = links.find(link => link.dataset.transportId === 'jab');
        jab.click();
        await until('the selection is sent', () => qrDialog.open && qrFrameShown() && caption.textContent === '2 items');
        check('the sender names them', [...senderItems.children].map(item => item.textContent).sort().join() === 'file.txt,large.bin' && !senderItems.hidden);
        closeSender();
        const archive = await fetch(links.find(link => link.matches('.archive-download')).href);
        check('the selection is downloaded', archive.ok && archive.headers.get('Content-Disposition').includes('files.tar.zst'));
        const boxes = [...listing.querySelectorAll('.select')];
        check('the head tells that these are all', selectAll.checked && boxes.length === 2);
        box('large.bin').click();
        selectAll.click();
        check('all are selected', selectAll.checked && boxes.every(box => box.checked) && chosen().every(names => names === 'file.txt,large.bin'));
        selectAll.click();
        box('file.txt').click();
        clearSelection.click();
        check('nothing is selected', clearSelection.hidden && color(folderRow) === plain && links.every((link, i) => link.href === before[i]) && folderName.textContent === '.');
    }

    // The empty rate field names the rate that serve then sends at.
    async function defaultRates() {
        openSender(document.querySelector('.barcode-transfer[data-transport-id="jab"][href*="file.txt"]'));
        const named = (layout = 'docked') => until('the default rate of ' + jabColorCount() + ' colors, ' + layout, () => jabFPS.placeholder === 'default (' + defaultFPS[layout][jabColorCount()] + ')');
        await named();
        if (senderOptions()) {
            for (const [value, layout] of [['symbol', 'single'], ['filled', 'docked'], ['', 'docked']]) {
                jabLayout.value = value;
                jabLayout.dispatchEvent(new Event('change'));
                await named(layout);
            }
            stepDropdown(jabLayout, -1);
            check('a step from the default layout leaves it', jabLayout.value === 'symbol');
            jabLayout.value = '';
        }
        // a build with two color counts has no menu for them
        for (const {value} of senderOptions() && jabColors ? [...jabColors.options].reverse() : []) {
            jabColors.value = value;
            jabColors.dispatchEvent(new Event('change'));
            await named();
        }
        closeSender();
    }

    async function openCamera(id) {
        cameraButton.click();
        scannerButton(id).click();
        await until(id + ' scanner runs', () => scanning && scanWorker && camStream);
        return camStream.getVideoTracks()[0];
    }

    async function scanner() {
        for (const {dataset} of scannerButtons) {
            let track = await openCamera(dataset.scannerId);
            if (typeof storeSeq !== 'undefined') await until('the ' + dataset.scannerId + ' scanner stores a frame', () => storeSeq > 0);
            closeCamera();
            check(dataset.scannerId + ' scanner is gone when closed', cameraIsOff(track) && !camDialog.open && !cameraButton.disabled);
            track = await openCamera(dataset.scannerId);
            scannerChange.click();
            check(dataset.scannerId + ' scanner is gone when another is to be chosen', cameraIsOff(track) && !scannerChoice.hidden);
            closeCamera();
        }
        // closed before the camera is there
        cameraButton.click();
        scannerButton('jab').click();
        closeCamera();
        await new Promise(r => setTimeout(r, 500));
        check('a camera that comes too late is not kept', !camStream && !scanWorker && !video.srcObject);

        const developer = developerMode;
        developerMode = false;
        const track = await openCamera('jab');
        scanResult({fileID: 1, have: 1, total: 3, done: false, name: '', size: 0});
        check('a transfer without a name yet', camProgress.textContent === 'receiving 1 of 3 frames');
        scanResult({fileID: 1, have: 2, total: 3, done: false, name: '<b>.bin', size: 1536});
        check('a transfer shows its name and size', camProgress.textContent === 'receiving <b>.bin (1.5 KiB), 2 of 3 frames');
        scanResult({fileID: 1, have: 3, total: 3, done: true, name: 'a.bin', data: new Uint8Array(3)});
        check('a received file ends the scan', cameraIsOff(track) && !saveButton.hidden && received.name === 'a.bin');
        check('diagnostics are for developers', readingsButton.hidden && !readings.length);
        anotherButton.click();
        developerMode = true;
        await openCamera('jab');
        await until('camera frames are noted', () => readings.length > 1);
        for (const fileID of [2, 1]) {
            frameSent = {started: performance.now(), capture_ms: Date.now()};
            noteReading({fileID, have: 1, total: 7 * fileID});
        }
        scanResult({fileID: 1, have: 3, total: 3, done: true, name: 'a.bin', data: new Uint8Array(3)});
        const file = readingsFile(), [about, ...frames] = (await file.text()).trim().split('\n').map(line => JSON.parse(line));
        check('the diagnostics have a line for each frame: ' + file.name, !readingsButton.hidden && /^[\d.]{10}_[\d:]{8}_a\.bin_diag\.jsonl$/.test(file.name) &&
            about.camera.width > 0 && !('deviceId' in about.camera) && frames.length === readings.length && frames.every(f => f.decode_ms >= 0 && f.capture_ms) &&
            frames.slice(0, -2).every(f => f.outcome === 'none' && f.error));
        const [other, own] = frames.slice(-2);
        check('they name no other file', other.outcome === 'foreign' && !('file_id' in other) && !('total' in other) && own.outcome === 'serve' && own.file_id === '00000001' && own.total === 7);
        check('they tell the browser in short: ' + about.device, /^Chrome\/\d+, Linux$/.test(about.device) && !JSON.stringify(about).includes('Mozilla'));
        developerMode = developer;
        anotherButton.click();
        const next = await openCamera('jab');
        scanResult({text: '<b>text</b>'});
        check('a received text ends the scan', cameraIsOff(next) && document.querySelector('#receivedText').value === '<b>text</b>');
        anotherButton.click();
        closeCamera();
        if (typeof storeQueue !== 'undefined') await storeQueue;
    }

    // The codes that the sender draws go to the scanner's worker, as a
    // camera that sees them well would bring them.
    async function earlyName() {
        for (const {dataset} of scannerButtons) {
            const id = dataset.scannerId;
            const link = document.querySelector('.barcode-transfer[data-transport-id="' + id + '"][href*="file.txt"]').cloneNode();
            link.href = link.href.replace('file.txt', 'large.bin') + '?fps=10';
            const worker = decoderWorker({workerURL: dataset.workerUrl});
            const view = document.createElement('canvas').getContext('2d', {willReadFrequently: true});
            const seen = [];
            const look = () => {
                const side = Math.max(stream.width, stream.height) * 6 + 60;
                view.canvas.width = view.canvas.height = side;
                view.fillStyle = '#fff';
                view.fillRect(0, 0, side, side);
                view.imageSmoothingEnabled = false;
                if (qrFrameShown()) view.drawImage(stream, 30, 30, stream.width * 6, stream.height * 6);
                const {buffer} = view.getImageData(0, 0, side, side).data;
                worker.postMessage({width: side, height: side, buffer}, [buffer]);
            };
            worker.onmessage = e => {
                if (e.data?.log) return;
                if (e.data && !e.data.miss) seen.push(e.data);
                look();
            };
            openSender(link);
            look();
            await until(id + ' scanner reads the name before the file is there', () => seen.some(r => r.name === 'large.bin' && r.size === 65536 && !r.done));
            check(id + ' sender of a stream offers the early name', !stillCode && !(id === 'jab' ? jabName : qrName).disabled);
            check(id + ' scanner starts without the name', seen[0]?.name === '' && seen[0]?.size === 0);
            worker.terminate();
            closeSender();
        }
    }

    async function recovery() {
        await openCamera('jab');
        const broken = scanWorker;
        broken.dispatchEvent(new ErrorEvent('error', {message: 'crashed'}));
        check('a crash of the decoder is shown', camProgress.textContent === 'decoder stopped: crashed' && !restartButton.hidden && !scanWorker);
        restartButton.click();
        check('the decoder starts again', scanWorker && scanWorker !== broken && scanning && restartButton.hidden);
        broken.dispatchEvent(new ErrorEvent('error', {message: 'late'}));
        check('the old decoder cannot stop the new one', scanWorker && scanning && restartButton.hidden);
        closeCamera();

        const button = scannerButton('jab'), {workerUrl} = button.dataset;
        for (const [what, url] of [['worker', '/missing.js'], ['wasm', '/nowasm/jabworker.js']]) {
            button.dataset.workerUrl = url;
            cameraButton.click();
            button.click();
            await until('a missing ' + what + ' is reported', () => /^(decoder stopped|JAB decoder)/.test(camProgress.textContent) && !restartButton.hidden && !scanWorker);
            closeCamera();
        }
        button.dataset.workerUrl = workerUrl;
        await openCamera('jab');
        closeCamera();
    }

    async function uploads() {
        const choose = (name, content) => {
            const files = new DataTransfer();
            files.items.add(new File([content], name));
            return files;
        };
        const settled = () => !uploadRequest && !uploadButton.disabled && !uploadInput.disabled && cancelUpload.disabled;
        document.querySelector('[data-open=uploadDialog]').click();
        uploadInput.files = choose('new.txt', 'new').files;
        uploadConfirm.checked = true;
        uploadButton.click();
        await until('an upload completes', () => uploadStatus.textContent === 'upload complete' && settled());
        check('the uploaded file is there', await (await fetch('/f/new.txt')).text() === 'new');

        uploadInput.files = choose('large.bin', new Uint8Array(32 << 20)).files;
        uploadButton.click();
        cancelUpload.click();
        await until('an upload is cancelled', () => uploadStatus.textContent === 'upload cancelled' && settled());

        const drop = files => listing.dispatchEvent(new DragEvent('drop', {dataTransfer: files, bubbles: true, cancelable: true}));
        drop(choose('file.txt', 'other'));
        check('a dropped file waits before it replaces one', uploadStatus.textContent.startsWith('Already listed') && !uploadRequest);
        drop(choose('new.txt', 'other')); // not listed yet, but on the server
        await until('the server refuses to replace a file unasked', () => uploadStatus.textContent.startsWith('not replaced: new.txt') && settled());
        check('the file is as it was', await (await fetch('/f/new.txt')).text() === 'new');
    }

    for (const part of [transfers, hiding, selection, defaultRates, scanner, earlyName, recovery, uploads]) {
        try { await part(); } catch (err) { check(part.name + ': ' + err.stack, false); }
    }
    await fetch('/page_check/result', {method: 'POST', body: lines.join('\n')});
})();
