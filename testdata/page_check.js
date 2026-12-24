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
            const {signal} = streamRequest;
            closeSender();
            check(id + ' sender stops its stream', signal.aborted && !qrDialog.open && !qrFrameShown());
        }
        const missing = document.querySelector('.barcode-transfer[href*="file.txt"]').cloneNode();
        missing.href = missing.href.replace('file.txt', 'missing.txt');
        openSender(missing);
        await until('a missing file is reported', () => qrStatus.textContent.startsWith('Could not prepare') && !qrStatus.hidden);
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

        const track = await openCamera('jab');
        scanResult({fileID: 1, have: 3, total: 3, done: true, name: 'a.bin', data: new Uint8Array(3)});
        check('a received file ends the scan', cameraIsOff(track) && !saveButton.hidden && received.name === 'a.bin');
        anotherButton.click();
        const next = await openCamera('jab');
        scanResult({text: '<b>text</b>'});
        check('a received text ends the scan', cameraIsOff(next) && document.querySelector('#receivedText').value === '<b>text</b>');
        anotherButton.click();
        closeCamera();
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
        check('the uploaded file is there', await (await fetch('/new.txt')).text() === 'new');

        uploadInput.files = choose('large.bin', new Uint8Array(32 << 20)).files;
        uploadButton.click();
        cancelUpload.click();
        await until('an upload is cancelled', () => uploadStatus.textContent === 'upload cancelled' && settled());

        const drop = files => listing.dispatchEvent(new DragEvent('drop', {dataTransfer: files, bubbles: true, cancelable: true}));
        drop(choose('file.txt', 'other'));
        check('a dropped file waits before it replaces one', uploadStatus.textContent.startsWith('Already listed') && !uploadRequest);
        drop(choose('new.txt', 'other')); // not listed yet, but on the server
        await until('the server refuses to replace a file unasked', () => uploadStatus.textContent.startsWith('not replaced: new.txt') && settled());
        check('the file is as it was', await (await fetch('/new.txt')).text() === 'new');
    }

    for (const part of [transfers, scanner, recovery, uploads]) {
        try { await part(); } catch (err) { check(part.name + ': ' + err.stack, false); }
    }
    await fetch('/page_check/result', {method: 'POST', body: lines.join('\n')});
})();
